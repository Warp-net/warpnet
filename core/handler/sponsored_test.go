//nolint:all
package handler

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	ffmpeg "github.com/Warp-net/ffmpeg-stripped"
	"github.com/Warp-net/warpnet/core/media-meta"
	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/video"
	"github.com/Warp-net/warpnet/core/wallet"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubSponsoredWallet struct {
	isDown    bool
	address   string
	staked    string
	unstaking []wallet.Unstaking
	balances  []string
	splitter  string
	pays      []wallet.Sponsorship
	payTx     string
	payErr    error
	checks    []wallet.Sponsorship
	isPaid    bool
	blockTime time.Time
	quotes    []wallet.Sponsorship
	quote     wallet.Quote
	retired   []string
	asked     []wallet.Sponsorship
	onChain   wallet.PaymentState
	chainErr  error
}

func (w *stubSponsoredWallet) Payment(_ context.Context, s wallet.Sponsorship, _ time.Time) (wallet.PaymentState, error) {
	w.asked = append(w.asked, s)
	return w.onChain, w.chainErr
}

func (w *stubSponsoredWallet) Splitters() []string {
	return append([]string{w.splitter}, w.retired...)
}

func (w *stubSponsoredWallet) Quote(_ context.Context, _ string, s wallet.Sponsorship) (wallet.Quote, error) {
	w.quotes = append(w.quotes, s)
	return w.quote, nil
}

func (w *stubSponsoredWallet) Address(_ context.Context, _ string) (string, error) {
	if w.address != "" {
		return w.address, nil
	}
	return "TAuthorAddress", nil
}

func (w *stubSponsoredWallet) Balance(_ context.Context, address string) (wallet.Account, error) {
	w.balances = append(w.balances, address)
	return wallet.Account{Staked: w.staked, Unstaking: w.unstaking}, nil
}

func (w *stubSponsoredWallet) Pay(_ context.Context, _ string, s wallet.Sponsorship) (wallet.Payment, error) {
	w.pays = append(w.pays, s)
	return wallet.Payment{PayTx: w.payTx}, w.payErr
}

func (w *stubSponsoredWallet) IsPaid(_ context.Context, _ string, s wallet.Sponsorship) (wallet.Receipt, error) {
	w.checks = append(w.checks, s)
	return wallet.Receipt{Confirmed: w.isPaid, BlockTime: w.blockTime}, nil
}

func (w *stubSponsoredWallet) IsAvailable(context.Context) bool { return !w.isDown }

type orderCheckingWallet struct {
	*stubSponsoredWallet
	orders      stubOrders
	isOrderKept bool
}

func (w *orderCheckingWallet) Pay(ctx context.Context, seed string, s wallet.Sponsorship) (wallet.Payment, error) {
	_, w.isOrderKept = w.orders["tweet-1/buyer-1"]
	return w.stubSponsoredWallet.Pay(ctx, seed, s)
}

func (w *stubSponsoredWallet) Splitter() string      { return w.splitter }
func (w *stubSponsoredWallet) MaxFeePercent() uint64 { return 5 }
func (w *stubSponsoredWallet) Network() string       { return "testnet" }

type stubOrders map[string]domain.Order

func (o stubOrders) Get(tweetId, buyerId string) (domain.Order, error) {
	got, ok := o[tweetId+"/"+buyerId]
	if !ok {
		return domain.Order{}, database.ErrOrderNotFound
	}
	return got, nil
}

func (o stubOrders) Save(order domain.Order) error {
	o[order.TweetId+"/"+order.BuyerId] = order
	return nil
}

func (o stubOrders) Delete(tweetId, buyerId string) error {
	delete(o, tweetId+"/"+buyerId)
	return nil
}

func (o stubOrders) CountConfirmed(buyerId string, from, to time.Time) (int, error) {
	var count int
	for _, order := range o {
		if order.BuyerId == buyerId && order.Confirmed && !order.CreatedAt.Before(from) && !order.CreatedAt.After(to) {
			count++
		}
	}
	return count, nil
}

func (o stubOrders) IsPayerTaken(payer string, buyerNodeIds []string) (bool, error) {
	for _, order := range o {
		if !slices.Contains(buyerNodeIds, order.BuyerNodeId) && order.Confirmed && order.Payer == payer {
			return true, nil
		}
	}
	return false, nil
}

func (o stubOrders) ListByBuyer(buyerId string) ([]domain.Order, error) {
	list := []domain.Order{}
	for _, order := range o {
		if order.BuyerId == buyerId {
			list = append(list, order)
		}
	}
	return list, nil
}

const testPayer = "TZEDAzs41eK4ipB9gaUnKbaWLvjyn2paQa"

type stubSponsoredSettings domain.SponsoredSettings

func (s stubSponsoredSettings) GetSponsoredSettings() (domain.SponsoredSettings, error) {
	return domain.SponsoredSettings(s), nil
}

func confirmedSales(buyerId string, count int, at time.Time) stubOrders {
	orders := stubOrders{}
	for i := range count {
		tweetId := "sold-" + strconv.Itoa(i)
		orders[tweetId+"/"+buyerId] = domain.Order{TweetId: tweetId, BuyerId: buyerId, Confirmed: true, CreatedAt: at}
	}
	return orders
}

type stubSponsoredUsers map[string]domain.User

func (u stubSponsoredUsers) Get(userId string) (domain.User, error) {
	got, ok := u[userId]
	if !ok {
		return domain.User{}, database.ErrUserNotFound
	}
	return got, nil
}

func (u stubSponsoredUsers) Create(user domain.User) (domain.User, error) {
	u[user.Id] = user
	return user, nil
}

func (u stubSponsoredUsers) GetByNodeID(nodeId string) (domain.User, error) {
	for _, user := range u {
		if user.NodeId == nodeId {
			return user, nil
		}
	}
	return domain.User{}, database.ErrUserNotFound
}

type stubSponsoredMedia struct {
	images map[string]domain.Base64Image
	videos map[string]domain.Base64Video
	copies map[string]domain.MediaCopy
}

func newStubSponsoredMedia() stubSponsoredMedia {
	return stubSponsoredMedia{
		images: map[string]domain.Base64Image{},
		videos: map[string]domain.Base64Video{},
		copies: map[string]domain.MediaCopy{},
	}
}

func (m stubSponsoredMedia) GetImage(userId, key string) (domain.Base64Image, error) {
	img, ok := m.images[userId+"/"+key]
	if !ok {
		return "", database.ErrMediaNotFound
	}
	return img, nil
}

func (m stubSponsoredMedia) GetVideo(userId, key string) (domain.Base64Video, error) {
	video, ok := m.videos[userId+"/"+key]
	if !ok {
		return "", database.ErrMediaNotFound
	}
	return video, nil
}

func (m stubSponsoredMedia) GetCopy(userId, key string) (domain.MediaCopy, error) {
	c, ok := m.copies[userId+"/"+key]
	if !ok {
		return domain.MediaCopy{}, database.ErrMediaNotFound
	}
	return c, nil
}

func (m stubSponsoredMedia) SetCopy(userId, key string, c domain.MediaCopy) error {
	m.copies[userId+"/"+key] = c
	return nil
}

func (m stubSponsoredMedia) ListCopies(userId, originalKey string) ([]domain.MediaCopy, error) {
	var copies []domain.MediaCopy
	for key, c := range m.copies {
		if strings.HasPrefix(key, userId+"/") && c.OriginalKey == originalKey {
			copies = append(copies, c)
		}
	}
	return copies, nil
}

func (m stubSponsoredMedia) SetImage(string, domain.Base64Image) (domain.ImageKey, error) {
	return "", nil
}

func (m stubSponsoredMedia) SetVideo(string, domain.Base64Video) (domain.VideoKey, error) {
	return "", nil
}

func (m stubSponsoredMedia) SetForeignImageWithTTL(userId, key string, img domain.Base64Image) error {
	m.images[userId+"/"+key] = img
	return nil
}

func (m stubSponsoredMedia) SetForeignVideoWithTTL(userId, key string, video domain.Base64Video) error {
	m.videos[userId+"/"+key] = video
	return nil
}

func testIdentityKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return key
}

func authorNode(t *testing.T, onVerify func(event.VerifyOrderEvent) ([]byte, error)) stubStreamer {
	t.Helper()
	return stubStreamer{genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
		assert.Equal(t, "author-node", nodeId)
		switch path {
		case event.PUBLIC_GET_TWEET:
			return json.Marshal(domain.Tweet{Id: "tweet-1", UserId: "author-1", Price: sponsoredPrice()})
		case event.PUBLIC_GET_WALLET_ADDRESS:
			assert.NotEmpty(t, data.(event.WalletAddressEvent).Payer, "the buyer names the wallet it will pay from")
			return json.Marshal(event.WalletAddressResponse{Address: "TAuthorAddress", Chain: "testnet", UserId: "author-1", Splitter: "TSplitter"})
		case event.PUBLIC_POST_SPONSORED_ORDER:
			return onVerify(data.(event.VerifyOrderEvent))
		}
		t.Fatalf("unexpected stream to %s", path)
		return nil, nil
	}}
}

var (
	// authorAddressReply is an author's node taking a buyer's payment.
	authorAddressReply = event.WalletAddressResponse{Address: "TAuthorAddress", Chain: "testnet", UserId: "author-1", Splitter: "TSplitter"}
	// orderLimitReply is an author's node refusing a buyer past its hourly limit.
	orderLimitReply = event.ResponseError{Code: 500, Message: ErrOrderLimit.Error()}
)

// answeringAuthor is an author's node that answers a buyer's wallet address
// request with reply and every claim with confirmed, counting both.
type answeringAuthor struct {
	t         *testing.T
	reply     any
	confirmed bool
	asks      int
	claims    int
}

func (a *answeringAuthor) GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
	switch path {
	case event.PUBLIC_GET_WALLET_ADDRESS:
		a.asks++
		return json.Marshal(a.reply)
	case event.PUBLIC_POST_SPONSORED_ORDER:
		a.claims++
		ev := data.(event.VerifyOrderEvent)
		return json.Marshal(event.OrderResponse{TweetId: ev.TweetId, TxId: ev.TxId, Confirmed: a.confirmed})
	}
	return authorNode(a.t, nil).GenericStream(nodeId, path, data)
}

func (a *answeringAuthor) NodeInfo() warpnet.NodeInfo { return warpnet.NodeInfo{} }

// reopenedOrder leaves an order whose first payment can no longer land, so the
// next attempt pays again unless something stops it.
func reopenedOrder(t *testing.T, w *stubSponsoredWallet) stubOrders {
	t.Helper()
	orders := stubOrders{}
	buyer := StreamNewOrderHandler(
		stubAuth{owner: domain.Owner{UserId: "buyer-1", Login: "bob"}}, testIdentityKey(t), w, orders,
		stubSponsoredUsers{"author-1": {Id: "author-1", NodeId: "author-node"}}, &answeringAuthor{t: t, reply: authorAddressReply},
	)
	_, err := buyer(marshal(t, event.NewOrderEvent{TweetId: "tweet-1", UserId: "author-1", Amount: "1500000"}), nil)
	require.NoError(t, err)
	require.Len(t, w.pays, 1)
	expired := orders["tweet-1/buyer-1"]
	expired.SentAt = time.Now().Add(-paymentLifetime - time.Second)
	orders["tweet-1/buyer-1"] = expired
	return orders
}

func TestStreamNewOrderHandler(t *testing.T) {
	owner := domain.Owner{UserId: "buyer-1", Login: "bob"}
	users := stubSponsoredUsers{"author-1": {Id: "author-1", NodeId: "author-node"}}
	confirm := func(ev event.VerifyOrderEvent) ([]byte, error) {
		return json.Marshal(event.OrderResponse{TweetId: ev.TweetId, TxId: ev.TxId, Confirmed: true})
	}
	pending := func(ev event.VerifyOrderEvent) ([]byte, error) {
		return json.Marshal(event.OrderResponse{TweetId: ev.TweetId, TxId: ev.TxId})
	}
	newHandler := func(w SponsoredWallet, orders OrderStorer, streamer SponsoredStreamer) warpnet.WarpHandlerFunc {
		return StreamNewOrderHandler(stubAuth{owner: owner}, testIdentityKey(t), w, orders, users, streamer)
	}
	order := marshal(t, event.NewOrderEvent{TweetId: "tweet-1", UserId: "author-1", Amount: "1500000"})

	for _, tt := range []struct {
		name string
		ev   event.NewOrderEvent
		want string
	}{
		{"empty tweet id", event.NewOrderEvent{UserId: "author-1"}, "order: empty tweet id"},
		{"empty user id", event.NewOrderEvent{TweetId: "tweet-1"}, "order: empty user id"},
		{"own tweet", event.NewOrderEvent{TweetId: "tweet-1", UserId: "buyer-1"}, "order: an own tweet is not for sale"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newHandler(&stubSponsoredWallet{}, stubOrders{}, stubStreamer{})(marshal(t, tt.ev), nil)
			assert.EqualError(t, err, tt.want)
		})
	}

	t.Run("pays the author's price and claims the tweet", func(t *testing.T) {
		w := &stubSponsoredWallet{address: "TBuyerAddress", splitter: "TSplitter", payTx: "tx-1"}
		orders := stubOrders{}
		var claimed event.VerifyOrderEvent
		resp, err := newHandler(w, orders, authorNode(t, func(ev event.VerifyOrderEvent) ([]byte, error) {
			claimed = ev
			return confirm(ev)
		}))(order, nil)
		require.NoError(t, err)
		assert.Equal(t, event.OrderResponse{TweetId: "tweet-1", TxId: "tx-1", Confirmed: true}, resp)

		require.Len(t, w.pays, 1)
		saved := orders["tweet-1/buyer-1"]
		assert.Equal(t, wallet.Sponsorship{
			Splitter: "TSplitter", OrderId: saved.ID(), Author: "TAuthorAddress", Buyer: "TBuyerAddress",
			Amount: "1500000", MaxFeePercent: 5, MaxTotal: "1575000",
		}, w.pays[0])
		assert.Len(t, saved.ID(), 64)
		assert.True(t, saved.Confirmed)
		assert.Equal(t, "TBuyerAddress", saved.Payer)
		assert.Equal(t, "1500000", saved.Amount)
		assert.Equal(t, "TAuthorAddress", saved.AuthorAddress)
		assert.Equal(t, "TSplitter", saved.Splitter)
		assert.Equal(t, event.VerifyOrderEvent{TweetId: "tweet-1", UserId: "buyer-1", TxId: "tx-1", Nonce: saved.Nonce, Payer: "TBuyerAddress"}, claimed)
		require.Len(t, w.asked, 1, "the splitter is asked before anything is paid")
		assert.Equal(t, saved.ID(), w.asked[0].OrderId)
	})

	t.Run("a saved receipt is claimed again, never paid twice", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter"}
		orders := stubOrders{"tweet-1/buyer-1": {TweetId: "tweet-1", BuyerId: "buyer-1", Nonce: "n1", TxId: "tx-0"}}
		resp, err := newHandler(w, orders, authorNode(t, confirm))(order, nil)
		require.NoError(t, err)
		assert.Empty(t, w.pays)
		assert.True(t, resp.(event.OrderResponse).Confirmed)
	})

	t.Run("an offline author leaves the paid receipt pending", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-2"}
		orders := stubOrders{}
		resp, err := newHandler(w, orders, authorNode(t, func(event.VerifyOrderEvent) ([]byte, error) {
			return nil, warpnet.ErrNodeIsOffline
		}))(order, nil)
		require.NoError(t, err)
		assert.Equal(t, event.OrderResponse{TweetId: "tweet-1", TxId: "tx-2", Confirmed: false}, resp)
		assert.Equal(t, "tx-2", orders["tweet-1/buyer-1"].TxId)
	})

	t.Run("an unreachable chain takes no payment and keeps no order", func(t *testing.T) {
		w := &stubSponsoredWallet{isDown: true, splitter: "TSplitter", payTx: "tx-1"}
		orders := stubOrders{}
		_, err := newHandler(w, orders, authorNode(t, confirm))(order, nil)
		assert.ErrorIs(t, err, ErrChainUnavailable)
		assert.Empty(t, w.pays)
		assert.Empty(t, orders)
	})

	t.Run("the order is kept before the payment is sent", func(t *testing.T) {
		orders := stubOrders{}
		w := &orderCheckingWallet{stubSponsoredWallet: &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}, orders: orders}
		_, err := newHandler(w, orders, authorNode(t, confirm))(order, nil)
		require.NoError(t, err)
		assert.True(t, w.isOrderKept, "a payment is never sent for an order the node could lose")
	})

	t.Run("a payment refused before sending keeps its order and is paid again under the same id", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payErr: errors.New("insufficient balance")}
		orders := stubOrders{}
		h := newHandler(w, orders, authorNode(t, confirm))
		_, err := h(order, nil)
		assert.EqualError(t, err, "insufficient balance")
		kept := orders["tweet-1/buyer-1"]
		assert.Empty(t, kept.TxId)
		assert.True(t, kept.SentAt.IsZero(), "nothing was sent, so nothing has to be waited out")

		w.payErr, w.payTx = nil, "tx-1"
		resp, err := h(order, nil)
		require.NoError(t, err)
		assert.True(t, resp.(event.OrderResponse).Confirmed)
		require.Len(t, w.pays, 2)
		assert.Equal(t, w.pays[0].OrderId, w.pays[1].OrderId, "a retry pays the same order, which the splitter takes only once")
	})

	t.Run("a payment whose answer was lost keeps its tx and is not paid again while it can land", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-lost", payErr: errors.New("payments: unavailable: no answer to the broadcast")}
		orders := stubOrders{}
		h := newHandler(w, orders, authorNode(t, pending))
		resp, err := h(order, nil)
		require.NoError(t, err, "the payment may be on chain: the buyer waits for it instead of paying again")
		assert.Equal(t, event.OrderResponse{TweetId: "tweet-1", TxId: "tx-lost"}, resp)
		assert.Equal(t, "tx-lost", orders["tweet-1/buyer-1"].TxId)

		_, err = h(order, nil)
		require.NoError(t, err)
		assert.Len(t, w.pays, 1, "a second try only claims the kept tx")
	})

	t.Run("a payment the engine never answered is found on chain rather than sent again", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payErr: fmt.Errorf("%w: timeout", wallet.ErrNoAnswer)}
		orders := stubOrders{}
		h := newHandler(w, orders, authorNode(t, confirm))
		_, err := h(order, nil)
		assert.ErrorIs(t, err, ErrPaymentUnknown)
		assert.Contains(t, orders, "tweet-1/buyer-1", "the order blocks another payment")

		w.payErr, w.payTx = nil, "tx-1"
		_, err = h(order, nil)
		assert.ErrorIs(t, err, ErrPaymentUnknown, "it may still land, so nothing is sent yet")
		assert.Len(t, w.pays, 1)

		w.onChain = wallet.PaymentState{Paid: true, Tx: "tx-landed"}
		resp, err := h(order, nil)
		require.NoError(t, err)
		assert.Equal(t, event.OrderResponse{TweetId: "tweet-1", TxId: "tx-landed", Confirmed: true}, resp, "the payment that landed is the one claimed")
		assert.Len(t, w.pays, 1)
	})

	t.Run("an unpaid order whose payment can no longer land is paid again under the same id", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		orders := stubOrders{}
		h := newHandler(w, orders, authorNode(t, pending))
		_, err := h(order, nil)
		require.NoError(t, err)
		_, err = h(order, nil)
		require.NoError(t, err)
		assert.Len(t, w.pays, 1, "within its lifetime the first payment is only waited for")

		expired := orders["tweet-1/buyer-1"]
		expired.SentAt = time.Now().Add(-paymentLifetime - time.Second)
		orders["tweet-1/buyer-1"] = expired
		w.payTx = "tx-2"
		resp, err := h(order, nil)
		require.NoError(t, err)
		assert.Equal(t, "tx-2", resp.(event.OrderResponse).TxId)
		require.Len(t, w.pays, 2)
		assert.Equal(t, w.pays[0].OrderId, w.pays[1].OrderId)
	})

	t.Run("a payment that reverted is paid again at once under the same id", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-reverted", payErr: fmt.Errorf("%w: REVERT opcode executed", wallet.ErrReverted)}
		orders := stubOrders{}
		h := newHandler(w, orders, authorNode(t, confirm))
		_, err := h(order, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "reverted")
		assert.Empty(t, orders["tweet-1/buyer-1"].TxId, "a reverted payment is no receipt to claim")

		w.payErr, w.payTx = nil, "tx-1"
		resp, err := h(order, nil)
		require.NoError(t, err)
		assert.True(t, resp.(event.OrderResponse).Confirmed)
		require.Len(t, w.pays, 2)
		assert.Equal(t, w.pays[0].OrderId, w.pays[1].OrderId)
	})

	t.Run("a paid order whose transaction is not listed yet waits instead of paying", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", onChain: wallet.PaymentState{Paid: true}}
		_, err := newHandler(w, stubOrders{}, authorNode(t, confirm))(order, nil)
		assert.ErrorIs(t, err, ErrPaymentPending)
		assert.Empty(t, w.pays)
	})

	t.Run("an order the splitter already recorded is not paid again", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payErr: fmt.Errorf("%w: recorded", wallet.ErrAlreadyPaid)}
		_, err := newHandler(w, stubOrders{}, authorNode(t, confirm))(order, nil)
		assert.ErrorIs(t, err, ErrPaymentPending)
	})

	t.Run("an author who cannot confirm a paid order leaves it pending", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-3"}
		resp, err := newHandler(w, stubOrders{}, authorNode(t, func(event.VerifyOrderEvent) ([]byte, error) {
			return json.Marshal(event.ResponseError{Code: 500, Message: "payments: chain data unavailable"})
		}))(order, nil)
		require.NoError(t, err, "the money is gone: an error here reads as a failed payment and invites another")
		assert.Equal(t, event.OrderResponse{TweetId: "tweet-1", TxId: "tx-3"}, resp)
	})

	t.Run("a network without a splitter takes no payment", func(t *testing.T) {
		w := &stubSponsoredWallet{}
		_, err := newHandler(w, stubOrders{}, authorNode(t, confirm))(order, nil)
		assert.EqualError(t, err, "order: sponsored payments are not open on testnet")
		assert.Empty(t, w.pays)
	})

	t.Run("the author's order limit stops the payment and says why", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		limited := stubStreamer{genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			if path == event.PUBLIC_GET_WALLET_ADDRESS {
				return json.Marshal(event.ResponseError{Code: 500, Message: ErrOrderLimit.Error()})
			}
			return authorNode(t, confirm).GenericStream(nodeId, path, data)
		}}
		_, err := newHandler(w, stubOrders{}, limited)(order, nil)
		assert.EqualError(t, err, ErrOrderLimit.Error())
		assert.Empty(t, w.pays)
	})

	t.Run("the author's stake demand stops the payment and says why", func(t *testing.T) {
		w := &stubSponsoredWallet{address: "TBuyerAddress", splitter: "TSplitter", payTx: "tx-1"}
		refusal := "order: the author sells only to buyers with at least 500 TRX on deposit"
		var asked event.WalletAddressEvent
		demanding := stubStreamer{genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			if path == event.PUBLIC_GET_WALLET_ADDRESS {
				asked = data.(event.WalletAddressEvent)
				return json.Marshal(event.ResponseError{Code: 500, Message: refusal})
			}
			return authorNode(t, confirm).GenericStream(nodeId, path, data)
		}}
		orders := stubOrders{}
		_, err := newHandler(w, orders, demanding)(order, nil)
		assert.EqualError(t, err, refusal)
		assert.Equal(t, event.WalletAddressEvent{Chain: "testnet", Payer: "TBuyerAddress"}, asked)
		assert.Empty(t, w.pays)
		assert.Empty(t, orders)
	})

	t.Run("a new order asks the author's node about the buyer once", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		author := &answeringAuthor{t: t, reply: authorAddressReply, confirmed: true}
		_, err := newHandler(w, stubOrders{}, author)(order, nil)
		require.NoError(t, err)
		assert.Equal(t, 1, author.asks)
	})

	t.Run("an order opened earlier is checked with the author again before it is paid", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		orders := reopenedOrder(t, w)
		kept := orders["tweet-1/buyer-1"]
		_, err := newHandler(w, orders, &answeringAuthor{t: t, reply: orderLimitReply})(order, nil)
		assert.EqualError(t, err, ErrOrderLimit.Error(), "the buyer reached the author's limit since the order was opened")
		assert.Len(t, w.pays, 1, "the payment the author would refuse is never sent")
		assert.Equal(t, kept, orders["tweet-1/buyer-1"], "the refused order is kept as it was")

		_, err = newHandler(w, orders, &answeringAuthor{t: t, reply: authorAddressReply, confirmed: true})(order, nil)
		require.NoError(t, err)
		require.Len(t, w.pays, 2)
		assert.Equal(t, w.pays[0].OrderId, w.pays[1].OrderId, "once the author takes it again, it is paid under the same id")
	})

	t.Run("a paid order is claimed even when the author would refuse a new payment now", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		orders := reopenedOrder(t, w)
		w.onChain = wallet.PaymentState{Paid: true, Tx: "tx-1"}
		author := &answeringAuthor{t: t, reply: orderLimitReply, confirmed: true}
		resp, err := newHandler(w, orders, author)(order, nil)
		require.NoError(t, err, "a paid order needs only its claim, which the author judges by the time it was paid")
		assert.Equal(t, 1, author.claims)
		assert.True(t, resp.(event.OrderResponse).Confirmed)
		assert.Len(t, w.pays, 1, "nothing is paid again")
	})

	t.Run("a payment that may still land is waited for without asking the author again", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		orders := stubOrders{}
		_, err := newHandler(w, orders, authorNode(t, pending))(order, nil)
		require.NoError(t, err)
		author := &answeringAuthor{t: t, reply: orderLimitReply}
		_, err = newHandler(w, orders, author)(order, nil)
		require.NoError(t, err, "an order whose payment can still land is waited for, not refused")
		assert.Zero(t, author.asks)
		assert.Len(t, w.pays, 1)
	})

	t.Run("an order opened earlier is not paid to a wallet the author left", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		orders := reopenedOrder(t, w)
		moved := &answeringAuthor{t: t, reply: event.WalletAddressResponse{Address: "TNewAuthorAddress", Chain: "testnet", UserId: "author-1", Splitter: "TSplitter"}}
		_, err := newHandler(w, orders, moved)(order, nil)
		assert.EqualError(t, err, "order: the author's wallet changed since this order was opened; nothing was paid")
		assert.Len(t, w.pays, 1)
	})

	t.Run("a price other than the one the buyer agreed to is never paid", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		orders := stubOrders{}
		_, err := newHandler(w, orders, authorNode(t, confirm))(marshal(t, event.NewOrderEvent{TweetId: "tweet-1", UserId: "author-1", Amount: "1000000"}), nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "now asks 1500000")
		assert.Empty(t, w.pays)
		assert.Empty(t, orders)
	})

	t.Run("an order with no agreed price is refused", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		_, err := newHandler(w, stubOrders{}, authorNode(t, confirm))(marshal(t, event.NewOrderEvent{TweetId: "tweet-1", UserId: "author-1"}), nil)
		assert.ErrorIs(t, err, ErrPriceUnagreed)
		assert.Empty(t, w.pays)
	})

	t.Run("a kept order is paid at its own price whatever is asked later", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payErr: errors.New("insufficient balance")}
		orders := stubOrders{}
		h := newHandler(w, orders, authorNode(t, confirm))
		_, _ = h(order, nil)
		w.payErr, w.payTx = nil, "tx-1"
		_, err := h(marshal(t, event.NewOrderEvent{TweetId: "tweet-1", UserId: "author-1", Amount: "9000000"}), nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "pays 1500000")
		assert.Len(t, w.pays, 1)
	})

	t.Run("pays through the splitter the author announces", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", retired: []string{"TOldSplitter"}, payTx: "tx-1"}
		announcing := stubStreamer{genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			if path == event.PUBLIC_GET_WALLET_ADDRESS {
				return json.Marshal(event.WalletAddressResponse{Address: "TAuthorAddress", Chain: "testnet", UserId: "author-1", Splitter: "TOldSplitter"})
			}
			return authorNode(t, confirm).GenericStream(nodeId, path, data)
		}}
		_, err := newHandler(w, stubOrders{}, announcing)(order, nil)
		require.NoError(t, err)
		require.Len(t, w.pays, 1)
		assert.Equal(t, "TOldSplitter", w.pays[0].Splitter)
	})

	t.Run("an author whose node names no splitter is not paid", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		silent := stubStreamer{genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			if path == event.PUBLIC_GET_WALLET_ADDRESS {
				return json.Marshal(event.WalletAddressResponse{Address: "TAuthorAddress", Chain: "testnet", UserId: "author-1"})
			}
			return authorNode(t, confirm).GenericStream(nodeId, path, data)
		}}
		orders := stubOrders{}
		_, err := newHandler(w, orders, silent)(order, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "needs an update")
		assert.Empty(t, w.pays)
		assert.Empty(t, orders)
	})

	t.Run("a splitter this node does not know is never paid", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		announcing := stubStreamer{genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			if path == event.PUBLIC_GET_WALLET_ADDRESS {
				return json.Marshal(event.WalletAddressResponse{Address: "TAuthorAddress", Chain: "testnet", UserId: "author-1", Splitter: "TStranger"})
			}
			return authorNode(t, confirm).GenericStream(nodeId, path, data)
		}}
		orders := stubOrders{}
		_, err := newHandler(w, orders, announcing)(order, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "TStranger")
		assert.Empty(t, w.pays)
		assert.Empty(t, orders)
	})
}

// A modified author node can show the buyer one price and answer the order a
// moment later with another. The order is held to the amount the buyer's client
// sends, the price the buyer saw.
func TestOrderIsHeldToTheAmountTheBuyerSaw(t *testing.T) {
	owner := domain.Owner{UserId: "buyer-1", Login: "bob"}
	users := stubSponsoredUsers{"author-1": {Id: "author-1", NodeId: "author-node"}}
	order := func(t *testing.T, w *stubSponsoredWallet, asked int64) error {
		t.Helper()
		author := stubStreamer{genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			switch path {
			case event.PUBLIC_GET_TWEET:
				return json.Marshal(domain.Tweet{Id: "tweet-1", UserId: "author-1", Price: &domain.Price{Units: big.NewInt(asked)}})
			case event.PUBLIC_GET_WALLET_ADDRESS:
				return json.Marshal(event.WalletAddressResponse{Address: "TAuthorAddress", Chain: "testnet", UserId: "author-1", Splitter: "TSplitter"})
			case event.PUBLIC_POST_SPONSORED_ORDER:
				ev := data.(event.VerifyOrderEvent)
				return json.Marshal(event.OrderResponse{TweetId: ev.TweetId, TxId: ev.TxId, Confirmed: true})
			}
			return nil, nil
		}}
		saw := marshal(t, event.NewOrderEvent{TweetId: "tweet-1", UserId: "author-1", Amount: "1000000"})
		_, err := StreamNewOrderHandler(stubAuth{owner: owner}, testIdentityKey(t), w, stubOrders{}, users, author)(saw, nil)
		return err
	}

	t.Run("a price raised after the buyer saw it is refused", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		err := order(t, w, 950_000_000)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "now asks 950000000")
		assert.Empty(t, w.pays)
	})

	t.Run("the price the buyer saw is paid", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", payTx: "tx-1"}
		require.NoError(t, order(t, w, 1_000_000))
		require.Len(t, w.pays, 1)
		assert.Equal(t, "1000000", w.pays[0].Amount)
		assert.Equal(t, "1050000", w.pays[0].MaxTotal)
	})
}

func TestStreamGetOrderQuoteHandler(t *testing.T) {
	owner := domain.Owner{UserId: "buyer-1", Login: "bob"}
	users := stubSponsoredUsers{"author-1": {Id: "author-1", NodeId: "author-node"}}
	newHandler := func(w SponsoredWallet, streamer SponsoredStreamer) warpnet.WarpHandlerFunc {
		return StreamGetOrderQuoteHandler(stubAuth{owner: owner}, testIdentityKey(t), w, users, streamer)
	}
	noVerify := func(event.VerifyOrderEvent) ([]byte, error) {
		t.Fatal("a quote must not claim anything")
		return nil, nil
	}

	for _, tt := range []struct {
		name string
		ev   event.GetOrderQuoteEvent
		want string
	}{
		{"empty tweet id", event.GetOrderQuoteEvent{UserId: "author-1"}, "order quote: empty tweet id"},
		{"empty user id", event.GetOrderQuoteEvent{TweetId: "tweet-1"}, "order quote: empty user id"},
		{"own tweet", event.GetOrderQuoteEvent{TweetId: "tweet-1", UserId: "buyer-1"}, "order quote: an own tweet is not for sale"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newHandler(&stubSponsoredWallet{}, stubStreamer{})(marshal(t, tt.ev), nil)
			assert.EqualError(t, err, tt.want)
		})
	}

	t.Run("quotes the author's price without paying", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", quote: wallet.Quote{
			Token: "TToken", FeePercent: 5, Fee: "75000", Total: "1575000", Balance: "3000000", TRX: "25000000",
			EnergyPrice: 100, BandwidthPrice: 1000, NetworkFee: "6726600",
			Steps: []wallet.QuoteStep{
				{Kind: "approve", Bandwidth: 345, Burn: "0"},
				{Kind: "pay", Energy: 63156, Bandwidth: 411, Burn: "6726600", Approximate: true},
			},
		}}
		resp, err := newHandler(w, authorNode(t, noVerify))(marshal(t, event.GetOrderQuoteEvent{TweetId: "tweet-1", UserId: "author-1"}), nil)
		require.NoError(t, err)

		require.Len(t, w.quotes, 1)
		assert.Equal(t, wallet.Sponsorship{Splitter: "TSplitter", Author: "TAuthorAddress", Amount: "1500000", MaxFeePercent: 5}, w.quotes[0])
		assert.Empty(t, w.pays)
		assert.Equal(t, event.OrderQuoteResponse{
			Token: "TToken", FeePercent: 5, Fee: "75000", Total: "1575000", Balance: "3000000", TRX: "25000000",
			EnergyPrice: 100, BandwidthPrice: 1000, NetworkFee: "6726600",
			Steps: []event.OrderQuoteStep{
				{Kind: "approve", Bandwidth: 345, Burn: "0"},
				{Kind: "pay", Energy: 63156, Bandwidth: 411, Burn: "6726600", Approximate: true},
			},
		}, resp)
	})

	t.Run("an author with the wallet off is refused as an order", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter"}
		author := &answeringAuthor{t: t, reply: event.ResponseError{Code: 500, Message: ErrPeerWalletOff.Error()}}
		_, err := newHandler(w, author)(marshal(t, event.GetOrderQuoteEvent{TweetId: "tweet-1", UserId: "author-1"}), nil)
		assert.ErrorIs(t, err, ErrAuthorWalletOff)
		assert.Empty(t, w.quotes)
	})

	t.Run("a network without a splitter has nothing to quote", func(t *testing.T) {
		w := &stubSponsoredWallet{}
		_, err := newHandler(w, authorNode(t, noVerify))(marshal(t, event.GetOrderQuoteEvent{TweetId: "tweet-1", UserId: "author-1"}), nil)
		assert.EqualError(t, err, "order: sponsored payments are not open on testnet")
		assert.Empty(t, w.quotes)
	})
}

func TestStreamVerifyOrderHandler(t *testing.T) {
	owner := domain.Owner{UserId: "author-1", Login: "alice"}
	buyerNode := newTestPeerID(t)
	users := stubSponsoredUsers{"buyer-1": {Id: "buyer-1", NodeId: buyerNode.String()}}
	paidTweet := stubTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) {
		return domain.Tweet{Id: tweetID, UserId: userID, Text: "paid", Price: sponsoredPrice()}, nil
	}}
	claim := event.VerifyOrderEvent{TweetId: "tweet-1", UserId: "buyer-1", TxId: "tx-1", Nonce: "n1"}
	fromBuyer := func() warpnet.WarpStream {
		_, s := stream.NewLoopbackStream(newTestPeerID(t), buyerNode, event.PUBLIC_POST_SPONSORED_ORDER)
		return s
	}
	var notified []domain.Notification
	notifier := stubModerationNotifier{addFn: func(not domain.Notification) error {
		notified = append(notified, not)
		return nil
	}}
	newHandler := func(w SponsoredWallet, tweets SponsoredTweetFetcher, orders OrderStorer) warpnet.WarpHandlerFunc {
		notified = nil
		return StreamVerifyOrderHandler(stubAuth{owner: owner}, testIdentityKey(t), w, tweets, orders, users, notifier, stubStreamer{}, stubSponsoredSettings{})
	}
	newDemandingHandler := func(w SponsoredWallet, orders OrderStorer) warpnet.WarpHandlerFunc {
		return StreamVerifyOrderHandler(stubAuth{owner: owner}, testIdentityKey(t), w, paidTweet, orders, users, notifier, stubStreamer{}, stubSponsoredSettings{MinStakeTRX: 500})
	}
	newChangedHandler := func(w SponsoredWallet, settings domain.SponsoredSettings) warpnet.WarpHandlerFunc {
		return StreamVerifyOrderHandler(stubAuth{owner: owner}, testIdentityKey(t), w, paidTweet, stubOrders{}, users, notifier, stubStreamer{}, stubSponsoredSettings(settings))
	}
	staking := event.VerifyOrderEvent{TweetId: "tweet-1", UserId: "buyer-1", TxId: "tx-1", Nonce: "n1", Payer: testPayer}

	t.Run("a staked payer is checked on chain and kept with the order", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, staked: "500000000"}
		orders := stubOrders{}
		resp, err := newDemandingHandler(w, orders)(marshal(t, staking), fromBuyer())
		require.NoError(t, err)
		assert.True(t, resp.(event.OrderResponse).Confirmed)
		assert.Equal(t, []string{testPayer}, w.balances)
		require.Len(t, w.checks, 1)
		assert.Equal(t, testPayer, w.checks[0].Buyer, "the chain must show this wallet paid, not just any")
		assert.Equal(t, testPayer, orders["tweet-1/buyer-1"].Payer)
		assert.Equal(t, buyerNode.String(), orders["tweet-1/buyer-1"].BuyerNodeId)
	})

	t.Run("too little stake is refused and nothing is confirmed", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, staked: "499999999"}
		orders := stubOrders{}
		_, err := newDemandingHandler(w, orders)(marshal(t, staking), fromBuyer())
		assert.EqualError(t, err, "order: the author sells only to buyers with at least 500 TRX on deposit")
		assert.Empty(t, orders)
	})

	t.Run("a stake raised after the payment does not refuse it", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, staked: "100000000", blockTime: time.Now().Add(-72 * time.Hour)}
		raised := domain.SponsoredSettings{MinStakeTRX: 500, PreviousMinStakeTRX: 100, ChangedAt: time.Now().Add(-48 * time.Hour)}
		resp, err := newChangedHandler(w, raised)(marshal(t, staking), fromBuyer())
		require.NoError(t, err, "the buyer paid while 100 TRX was asked, and a claim seen days later must not take the purchase away")
		assert.True(t, resp.(event.OrderResponse).Confirmed)

		w.blockTime = time.Now().Add(-time.Hour)
		_, err = newChangedHandler(w, raised)(marshal(t, staking), fromBuyer())
		assert.EqualError(t, err, "order: the author sells only to buyers with at least 500 TRX on deposit", "a payment made after the change meets the new rule")
	})

	t.Run("a payment still landing when the stake was raised is held to the old one", func(t *testing.T) {
		raised := domain.SponsoredSettings{MinStakeTRX: 500, PreviousMinStakeTRX: 100, ChangedAt: time.Now().Add(-time.Hour)}
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, staked: "100000000", blockTime: raised.ChangedAt.Add(domain.MinStakeChangeWindow / 2)}
		resp, err := newChangedHandler(w, raised)(marshal(t, staking), fromBuyer())
		require.NoError(t, err, "the author checked this buyer under 100 TRX just before raising it, and the payment landed minutes later")
		assert.True(t, resp.(event.OrderResponse).Confirmed)
	})

	t.Run("a claim that names no payer is refused when a stake is asked", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, staked: "500000000"}
		_, err := newDemandingHandler(w, stubOrders{})(marshal(t, claim), fromBuyer())
		assert.EqualError(t, err, "order: the author sells only to buyers with at least 500 TRX on deposit")
		assert.Empty(t, w.balances)
	})

	t.Run("a wallet that already paid for another node is refused", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, staked: "500000000"}
		orders := stubOrders{"tweet-0/buyer-0": {TweetId: "tweet-0", BuyerId: "buyer-0", BuyerNodeId: "other-node", Payer: testPayer, Confirmed: true}}
		_, err := newDemandingHandler(w, orders)(marshal(t, staking), fromBuyer())
		assert.ErrorIs(t, err, ErrPayerTaken)
		assert.NotContains(t, orders, "tweet-1/buyer-1")
	})

	t.Run("a stake unstaked after paying is still locked, so the claim goes through", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, staked: "100000000", unstaking: []wallet.Unstaking{{Amount: "400000000", AvailableAt: 1}}}
		resp, err := newDemandingHandler(w, stubOrders{})(marshal(t, staking), fromBuyer())
		require.NoError(t, err)
		assert.True(t, resp.(event.OrderResponse).Confirmed)
	})

	t.Run("a stake first asked after the payment holds the claim to no stake", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, blockTime: time.Now().Add(-2 * time.Hour)}
		enabled := domain.SponsoredSettings{MinStakeTRX: 500, ChangedAt: time.Now().Add(-time.Hour)}
		resp, err := newChangedHandler(w, enabled)(marshal(t, claim), fromBuyer())
		require.NoError(t, err, "a node that paid before the stake was asked must not lose its money")
		assert.True(t, resp.(event.OrderResponse).Confirmed)

		w.blockTime = time.Now()
		enabled.ChangedAt = time.Now().Add(-domain.MinStakeChangeWindow - time.Minute)
		_, err = newChangedHandler(w, enabled)(marshal(t, claim), fromBuyer())
		assert.EqualError(t, err, "order: the author sells only to buyers with at least 500 TRX on deposit", "a payment made once the change settled meets the new rule")
	})

	t.Run("a payer named in another form of the same address is refused", func(t *testing.T) {
		for _, payer := range []string{"41ff21468791a710e549e6fbb3b7b6df5324b893c5", " " + testPayer, "0x41FF21468791A710E549E6FBB3B7B6DF5324B893C5"} {
			w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, staked: "500000000"}
			hexClaim := staking
			hexClaim.Payer = payer
			_, err := newHandler(w, paidTweet, stubOrders{})(marshal(t, hexClaim), fromBuyer())
			assert.ErrorIs(t, err, ErrPayerAddress, payer)
			assert.Empty(t, w.checks)
		}
	})

	t.Run("a node signed up again keeps its wallet", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, staked: "500000000"}
		orders := stubOrders{"tweet-0/buyer-old": {TweetId: "tweet-0", BuyerId: "buyer-old", BuyerNodeId: buyerNode.String(), Payer: testPayer, Confirmed: true}}
		resp, err := newDemandingHandler(w, orders)(marshal(t, staking), fromBuyer())
		require.NoError(t, err)
		assert.True(t, resp.(event.OrderResponse).Confirmed)
	})

	t.Run("without a stake demand a named payer is still the one checked", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true}
		resp, err := newHandler(w, paidTweet, stubOrders{})(marshal(t, staking), fromBuyer())
		require.NoError(t, err)
		assert.True(t, resp.(event.OrderResponse).Confirmed)
		assert.Empty(t, w.balances)
		require.Len(t, w.checks, 1)
		assert.Equal(t, testPayer, w.checks[0].Buyer)
	})

	t.Run("confirms a payment bound to this buyer and records it", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true}
		orders := stubOrders{}
		resp, err := newHandler(w, paidTweet, orders)(marshal(t, claim), fromBuyer())
		require.NoError(t, err)
		assert.True(t, resp.(event.OrderResponse).Confirmed)

		want := domain.Order{TweetId: "tweet-1", BuyerId: "buyer-1", Nonce: "n1"}
		require.Len(t, w.checks, 1)
		assert.Equal(t, wallet.Sponsorship{Splitter: "TSplitter", OrderId: want.ID(), Author: "TAuthorAddress", Amount: "1500000"}, w.checks[0])
		assert.True(t, orders["tweet-1/buyer-1"].Confirmed)
		assert.Empty(t, notified, "one order is no news")
	})

	t.Run("the order that reaches the hourly limit tells the author", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true}
		orders := confirmedSales("buyer-1", domain.OrderLimit-1, time.Now().Add(-time.Minute))
		resp, err := newHandler(w, paidTweet, orders)(marshal(t, claim), fromBuyer())
		require.NoError(t, err)
		assert.True(t, resp.(event.OrderResponse).Confirmed)

		require.Len(t, notified, 1)
		assert.Equal(t, domain.NotificationOrderLimitType, notified[0].Type)
		assert.Equal(t, "author-1", notified[0].RecepientId)
		assert.Equal(t, "buyer-1", notified[0].ActorId)
		assert.Contains(t, notified[0].Text, "bought 10 of your tweets within an hour")
	})

	t.Run("a pending payment is not recorded", func(t *testing.T) {
		orders := stubOrders{}
		resp, err := newHandler(&stubSponsoredWallet{splitter: "TSplitter"}, paidTweet, orders)(marshal(t, claim), fromBuyer())
		require.NoError(t, err)
		assert.False(t, resp.(event.OrderResponse).Confirmed)
		assert.Empty(t, orders)
	})

	t.Run("a claim from another node is refused", func(t *testing.T) {
		_, stranger := stream.NewLoopbackStream(newTestPeerID(t), newTestPeerID(t), event.PUBLIC_POST_SPONSORED_ORDER)
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true}
		_, err := newHandler(w, paidTweet, stubOrders{})(marshal(t, claim), stranger)
		assert.ErrorIs(t, err, warpnet.ErrForeignAuthor)
		assert.Empty(t, w.checks)
	})

	t.Run("a free tweet is not for sale", func(t *testing.T) {
		_, err := newHandler(&stubSponsoredWallet{splitter: "TSplitter"}, stubTweetRepo{}, stubOrders{})(marshal(t, claim), fromBuyer())
		assert.EqualError(t, err, "order: tweet is not sponsored")
	})

	t.Run("a buyer one order short of the hourly limit is confirmed", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true}
		orders := confirmedSales("buyer-1", domain.OrderLimit-1, time.Now().Add(-time.Minute))
		resp, err := newHandler(w, paidTweet, orders)(marshal(t, claim), fromBuyer())
		require.NoError(t, err)
		assert.True(t, resp.(event.OrderResponse).Confirmed)
	})

	t.Run("a buyer past the hourly limit waits", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true}
		orders := confirmedSales("buyer-1", domain.OrderLimit, time.Now().Add(-time.Minute))
		resp, err := newHandler(w, paidTweet, orders)(marshal(t, claim), fromBuyer())
		require.NoError(t, err, "a node that paid past the limit is not an error, it waits")
		assert.False(t, resp.(event.OrderResponse).Confirmed)
		assert.NotContains(t, orders, "tweet-1/buyer-1")

		orders = confirmedSales("buyer-1", domain.OrderLimit, time.Now().Add(-2*time.Hour))
		resp, err = newHandler(w, paidTweet, orders)(marshal(t, claim), fromBuyer())
		require.NoError(t, err)
		assert.True(t, resp.(event.OrderResponse).Confirmed, "an hour later the order goes through")
	})

	t.Run("a payment whose claim was held up waits for the hour, it is not lost", func(t *testing.T) {
		paidAt := time.Now().Add(-48 * time.Hour)
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, blockTime: paidAt}
		orders := confirmedSales("buyer-1", domain.OrderLimit, time.Now().Add(-10*time.Minute))
		for range 3 {
			resp, err := newHandler(w, paidTweet, orders)(marshal(t, claim), fromBuyer())
			require.NoError(t, err)
			assert.False(t, resp.(event.OrderResponse).Confirmed, "ten orders were confirmed in the last hour")
		}
		assert.NotContains(t, orders, "tweet-1/buyer-1")

		for key, sold := range orders {
			sold.CreatedAt = sold.CreatedAt.Add(-domain.OrderLimitWindow)
			orders[key] = sold
		}
		resp, err := newHandler(w, paidTweet, orders)(marshal(t, claim), fromBuyer())
		require.NoError(t, err)
		assert.True(t, resp.(event.OrderResponse).Confirmed, "the same transaction, its block time unchanged, goes through once the hour frees")
		assert.Equal(t, "tx-1", orders["tweet-1/buyer-1"].TxId)
	})

	t.Run("orders paid long before the limit filled wait as well", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, blockTime: time.Now().Add(-3 * time.Hour)}
		orders := confirmedSales("buyer-1", domain.OrderLimit, time.Now().Add(-30*time.Minute))
		resp, err := newHandler(w, paidTweet, orders)(marshal(t, claim), fromBuyer())
		require.NoError(t, err)
		assert.False(t, resp.(event.OrderResponse).Confirmed, "the limit caps what a buyer gets in an hour, whenever it paid")
		assert.Empty(t, notified, "a waiting claim tells the author nothing")
	})

	t.Run("an order is kept at the moment it is confirmed, not at its block time", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", isPaid: true, blockTime: time.Now().Add(-3 * time.Hour)}
		orders := stubOrders{}
		before := time.Now()
		resp, err := newHandler(w, paidTweet, orders)(marshal(t, claim), fromBuyer())
		require.NoError(t, err)
		require.True(t, resp.(event.OrderResponse).Confirmed)
		createdAt := orders["tweet-1/buyer-1"].CreatedAt
		assert.False(t, createdAt.Before(before))
		assert.False(t, createdAt.After(time.Now()))

		count, err := orders.CountConfirmed("buyer-1", before, time.Now())
		require.NoError(t, err)
		assert.Equal(t, 1, count, "the hour counts it from when it was delivered")
	})

	t.Run("an unpaid claim keeps nothing", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter", blockTime: time.Now().Add(-time.Minute)}
		orders := stubOrders{}
		resp, err := newHandler(w, paidTweet, orders)(marshal(t, claim), fromBuyer())
		require.NoError(t, err)
		assert.False(t, resp.(event.OrderResponse).Confirmed)
		assert.Empty(t, orders)
	})

	t.Run("a confirmed order is not verified again", func(t *testing.T) {
		w := &stubSponsoredWallet{splitter: "TSplitter"}
		orders := stubOrders{"tweet-1/buyer-1": {TweetId: "tweet-1", BuyerId: "buyer-1", TxId: "tx-1", Confirmed: true}}
		resp, err := newHandler(w, paidTweet, orders)(marshal(t, claim), fromBuyer())
		require.NoError(t, err)
		assert.True(t, resp.(event.OrderResponse).Confirmed)
		assert.Empty(t, w.checks)
	})

	for _, tt := range []struct {
		name string
		ev   event.VerifyOrderEvent
		want string
	}{
		{"empty tweet id", event.VerifyOrderEvent{UserId: "buyer-1", TxId: "tx", Nonce: "n"}, "order: empty tweet id"},
		{"empty user id", event.VerifyOrderEvent{TweetId: "t", TxId: "tx", Nonce: "n"}, "order: empty user id"},
		{"empty tx id", event.VerifyOrderEvent{TweetId: "t", UserId: "buyer-1", Nonce: "n"}, "order: empty tx id"},
		{"empty nonce", event.VerifyOrderEvent{TweetId: "t", UserId: "buyer-1", TxId: "tx"}, "order: empty nonce"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newHandler(&stubSponsoredWallet{}, paidTweet, stubOrders{})(marshal(t, tt.ev), fromBuyer())
			assert.EqualError(t, err, tt.want)
		})
	}
}

func TestStreamGetSponsoredTweetHandler(t *testing.T) {
	own, buyerNode, strangerNode := newTestPeerID(t), newTestPeerID(t), newTestPeerID(t)
	full := domain.Tweet{Id: "tweet-1", UserId: "author-1", Text: "paid", ImageKeys: []string{"img-1"}, Price: sponsoredPrice()}
	tweets := stubTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) { return full, nil }}
	req := marshal(t, event.GetTweetEvent{UserId: "author-1", TweetId: "tweet-1"})
	streamFrom := func(remote warpnet.WarpPeerID) warpnet.WarpStream {
		_, s := stream.NewLoopbackStream(own, remote, event.PUBLIC_GET_SPONSORED_TWEET)
		return s
	}

	t.Run("on the author's node", func(t *testing.T) {
		users := stubSponsoredUsers{
			"buyer-1":    {Id: "buyer-1", NodeId: buyerNode.String()},
			"stranger-1": {Id: "stranger-1", NodeId: strangerNode.String()},
		}
		orders := stubOrders{"tweet-1/buyer-1": {TweetId: "tweet-1", BuyerId: "buyer-1", Confirmed: true}}
		media := newStubSponsoredMedia()
		image, _ := imageWithMetadata(t, "author-1")
		media.images["author-1/img-1"] = domain.Base64Image(image)
		h := StreamGetSponsoredTweetHandler(stubAuth{owner: domain.Owner{UserId: "author-1"}}, testSignerKey, tweets, orders, media, newStubSponsoredMedia(), users,
			stubStreamer{nodeInfo: warpnet.NodeInfo{ID: own, OwnerId: "author-1"}}, stubVideoEditor{})

		resp, err := h(req, streamFrom(own))
		require.NoError(t, err)
		assert.Equal(t, full, resp, "the author reads the own tweet")

		resp, err = h(req, streamFrom(buyerNode))
		require.NoError(t, err)
		bought := resp.(domain.Tweet)
		assert.Equal(t, "paid", bought.Text, "a confirmed buyer gets the full tweet")
		require.Len(t, bought.ImageKeys, 1)
		assert.NotEqual(t, "img-1", bought.ImageKeys[0], "a confirmed buyer gets a copy of the image, not the original")

		resp, err = h(req, streamFrom(strangerNode))
		require.NoError(t, err)
		assert.Equal(t, domain.Tweet{}, resp, "someone who did not pay gets nothing")

		_, err = h(req, streamFrom(newTestPeerID(t)))
		assert.ErrorIs(t, err, database.ErrUserNotFound, "an unknown node gets nothing")
	})

	t.Run("on the buyer's node", func(t *testing.T) {
		users := stubSponsoredUsers{"author-1": {Id: "author-1", NodeId: "author-node"}}
		auth := stubAuth{owner: domain.Owner{UserId: "buyer-1"}}
		var paths []stream.WarpRoute
		confirmed := true
		streamer := stubStreamer{
			nodeInfo: warpnet.NodeInfo{ID: own, OwnerId: "buyer-1"},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				assert.Equal(t, "author-node", nodeId)
				paths = append(paths, path)
				if path == event.PUBLIC_POST_SPONSORED_ORDER {
					return json.Marshal(event.OrderResponse{TweetId: "tweet-1", TxId: "tx-1", Confirmed: confirmed})
				}
				return json.Marshal(full)
			},
		}

		resp, err := StreamGetSponsoredTweetHandler(auth, testSignerKey, tweets, stubOrders{}, newStubSponsoredMedia(), newStubSponsoredMedia(), users, streamer, stubVideoEditor{})(req, streamFrom(own))
		require.NoError(t, err)
		assert.Equal(t, domain.Tweet{}, resp, "nothing bought, nothing shown")
		assert.Empty(t, paths, "nothing bought, nothing asked")

		paying := stubOrders{"tweet-1/buyer-1": {TweetId: "tweet-1", BuyerId: "buyer-1", Nonce: "n1"}}
		resp, err = StreamGetSponsoredTweetHandler(auth, testSignerKey, tweets, paying, newStubSponsoredMedia(), newStubSponsoredMedia(), users, streamer, stubVideoEditor{})(req, streamFrom(own))
		require.NoError(t, err)
		assert.Equal(t, domain.Tweet{}, resp, "an order without a tx has nothing to claim yet")
		assert.Empty(t, paths, "an order without a tx asks the author nothing")

		orders := stubOrders{"tweet-1/buyer-1": {TweetId: "tweet-1", BuyerId: "buyer-1", TxId: "tx-1", Nonce: "n1"}}
		h := StreamGetSponsoredTweetHandler(auth, testSignerKey, tweets, orders, newStubSponsoredMedia(), newStubSponsoredMedia(), users, streamer, stubVideoEditor{})

		confirmed = false
		resp, err = h(req, streamFrom(own))
		require.NoError(t, err, "a pending receipt is a state, not a failure the node logs")
		assert.Equal(t, event.OrderResponse{TweetId: "tweet-1", TxId: "tx-1"}, resp, "a receipt the author has not confirmed yet is still pending")

		confirmed = true
		paths = nil
		resp, err = h(req, streamFrom(own))
		require.NoError(t, err)
		assert.Equal(t, "paid", resp.(domain.Tweet).Text, "opening the tweet claims the receipt again")
		assert.Equal(t, []stream.WarpRoute{event.PUBLIC_POST_SPONSORED_ORDER, event.PUBLIC_GET_SPONSORED_TWEET}, paths)
		assert.Equal(t, "paid", orders["tweet-1/buyer-1"].Tweet.Text, "the bought tweet is kept with the order")

		paths = nil
		_, err = h(req, streamFrom(own))
		require.NoError(t, err)
		assert.Empty(t, paths, "a kept tweet needs no author")

		resp, err = h(req, streamFrom(strangerNode))
		require.NoError(t, err)
		assert.Equal(t, domain.Tweet{}, resp, "a buyer never passes the tweet on")
	})
}

func TestSponsoredCopy_NamesItsBuyer(t *testing.T) {
	own, buyerNode := testSignerID, newTestPeerID(t)
	image, imageKey := imageWithMetadata(t, "author-1")
	video, videoKey := videoWithMetadata(t, "author-1")
	media := newStubSponsoredMedia()
	media.images["author-1/"+imageKey] = domain.Base64Image(image)
	media.videos["author-1/"+videoKey] = domain.Base64Video(video)
	copies := newStubSponsoredMedia()

	full := domain.Tweet{Id: "tweet-1", UserId: "author-1", Text: "paid", ImageKeys: []string{imageKey}, VideoKey: &videoKey, Price: sponsoredPrice()}
	tweets := stubTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) { return full, nil }}
	order := domain.Order{
		TweetId: "tweet-1", AuthorId: "author-1", BuyerId: "buyer-1", Nonce: "n1", TxId: "tx-1",
		Confirmed: true, CreatedAt: time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC),
	}
	users := stubSponsoredUsers{"buyer-1": {Id: "buyer-1", Username: "leaker", NodeId: buyerNode.String()}}
	streamer := stubStreamer{nodeInfo: warpnet.NodeInfo{ID: own, OwnerId: "author-1"}}
	fromBuyer := func(route warpnet.WarpProtocolID) warpnet.WarpStream {
		_, s := stream.NewLoopbackStream(own, buyerNode, route)
		return s
	}

	orders := stubOrders{
		"tweet-1/buyer-1": order,
		"tweet-2/buyer-1": {TweetId: "tweet-2", BuyerId: "buyer-1", Confirmed: true, CreatedAt: order.CreatedAt.Add(3 * time.Hour)},
		"tweet-3/buyer-1": {TweetId: "tweet-3", BuyerId: "buyer-1", Confirmed: true, CreatedAt: order.CreatedAt.Add(-72 * time.Hour)},
	}
	resp, err := StreamGetSponsoredTweetHandler(stubAuth{owner: domain.Owner{UserId: "author-1"}}, testSignerKey, tweets,
		orders, media, copies, users, streamer, stubVideoEditor{},
	)(marshal(t, event.GetTweetEvent{UserId: "author-1", TweetId: "tweet-1"}), fromBuyer(event.PUBLIC_GET_SPONSORED_TWEET))
	require.NoError(t, err)
	bought := resp.(domain.Tweet)
	require.Len(t, bought.ImageKeys, 1)
	require.NotNil(t, bought.VideoKey)
	assert.NotEqual(t, imageKey, bought.ImageKeys[0], "the buyer never learns the original's key")
	assert.NotEqual(t, videoKey, *bought.VideoKey, "the buyer never learns the original's key")
	watermark, err := media_meta.WatermarkPNG(rawOf(t, image), "buyer-1")
	require.NoError(t, err)
	assert.True(t, copies.copies["author-1/"+bought.ImageKeys[0]].IsPixelMarked, "the copy carries the buyer's pixel mark")
	assert.Equal(t, watermark, copies.copies["author-1/"+bought.ImageKeys[0]].Watermark, "the watermark names the buyer by id")

	author := domain.User{Id: "author-1", NodeId: testSignerID.String()}
	traceBuyer := StreamGetCopyBuyerHandler(stubAuth{owner: domain.Owner{UserId: "author-1"}}, []ed25519.PrivateKey{testSignerKey}, tweets, orders, media, copies, stubVideoEditor{})
	want := event.CopyBuyerResponse{
		TweetId: "tweet-1", BuyerId: "buyer-1", OrderId: order.ID(), TxId: "tx-1", SoldAt: order.CreatedAt, DailyOrdersCount: 2,
	}

	getImage := StreamGetSponsoredImageHandler(streamer, testSignerKey, media, copies, users)
	served, err := getImage(marshal(t, event.GetImageEvent{UserId: "author-1", Key: bought.ImageKeys[0]}), fromBuyer(event.PUBLIC_GET_SPONSORED_IMAGE))
	require.NoError(t, err)
	copied := served.(event.GetImageResponse).File
	assert.NoError(t, media_meta.VerifyForeignImage(author, bought.ImageKeys[0], copied), "the buyer's node takes the copy for the author's image")
	assert.NotEqual(t, pixelsOf(t, image), pixelsOf(t, copied), "the buyer's name is drawn over the image")
	traced, err := traceBuyer(marshal(t, event.GetCopyBuyerEvent{File: copied}), nil)
	require.NoError(t, err)
	assert.Equal(t, want, traced)

	// After a new login and password the author's node private key is new: the
	// copy sold before is still traced with the old key further down the list.
	newKey := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	afterChange := StreamGetCopyBuyerHandler(stubAuth{owner: domain.Owner{UserId: "author-1"}}, []ed25519.PrivateKey{newKey, testSignerKey}, tweets, orders, media, copies, stubVideoEditor{})
	traced, err = afterChange(marshal(t, event.GetCopyBuyerEvent{File: copied}), nil)
	require.NoError(t, err)
	assert.Equal(t, want, traced, "an old copy is traced after the author's NodeId changed")
	_, err = StreamGetCopyBuyerHandler(stubAuth{owner: domain.Owner{UserId: "author-1"}}, []ed25519.PrivateKey{newKey}, tweets, orders, media, copies, stubVideoEditor{})(
		marshal(t, event.GetCopyBuyerEvent{File: copied}), nil)
	assert.Error(t, err, "without the old key the copy is not this node's sale")

	served, err = getImage(marshal(t, event.GetImageEvent{UserId: "author-1", Key: bought.ImageKeys[0]}), fromBuyer(event.PUBLIC_GET_SPONSORED_IMAGE))
	require.NoError(t, err)
	assert.Equal(t, copied, served.(event.GetImageResponse).File, "a rebuilt copy is the same file")

	served, err = StreamGetSponsoredVideoHandler(streamer, testSignerKey, media, copies, users)(
		marshal(t, event.GetVideoEvent{UserId: "author-1", Key: *bought.VideoKey}), fromBuyer(event.PUBLIC_GET_SPONSORED_VIDEO))
	require.NoError(t, err)
	copied = served.(event.GetVideoResponse).File
	assert.NoError(t, media_meta.VerifyForeignVideo(author, *bought.VideoKey, copied), "the buyer's node takes the copy for the author's video")
	traced, err = traceBuyer(marshal(t, event.GetCopyBuyerEvent{File: copied}), nil)
	require.NoError(t, err)
	assert.Equal(t, want, traced)
}

func TestSponsoredVideoCopy_FramesNameTheBuyer(t *testing.T) {
	clip := buildTestClip(t)
	editor := video.NewFFmpeg(ratelimit.NewSemaphore(1))
	metadata, err := media_meta.BuildMetadata(signingInformer{"author-1"}.NodeInfo(), testSignerKey, ownerOf("author-1"), "")
	require.NoError(t, err)
	original, err := signUploadedVideo(mp4DataURL(clip), metadata)
	require.NoError(t, err)
	videoKey := contentKeyOf(string(original))

	own := testSignerID
	media := newStubSponsoredMedia()
	media.videos["author-1/"+videoKey] = original
	copies := newStubSponsoredMedia()
	full := domain.Tweet{Id: "tweet-1", UserId: "author-1", Text: "paid", VideoKey: &videoKey, Price: sponsoredPrice()}
	tweets := stubTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) { return full, nil }}
	auth := stubAuth{owner: domain.Owner{UserId: "author-1"}}
	streamer := stubStreamer{nodeInfo: warpnet.NodeInfo{ID: own, OwnerId: "author-1"}}
	orders := stubOrders{}
	users := stubSponsoredUsers{}
	bought := map[string]string{}
	for i, buyerId := range []string{"buyer-1", "buyer-2", "buyer-3"} {
		buyerNode := newTestPeerID(t)
		users[buyerId] = domain.User{Id: buyerId, NodeId: buyerNode.String()}
		orders["tweet-1/"+buyerId] = domain.Order{
			TweetId: "tweet-1", AuthorId: "author-1", BuyerId: buyerId, Nonce: buyerId, TxId: "tx-" + buyerId,
			Confirmed: true, CreatedAt: time.Date(2026, 11, 10, 12, i, 0, 0, time.UTC),
		}
		_, s := stream.NewLoopbackStream(own, buyerNode, event.PUBLIC_GET_SPONSORED_TWEET)
		resp, err := StreamGetSponsoredTweetHandler(auth, testSignerKey, tweets, orders, media, copies, users, streamer, editor)(
			marshal(t, event.GetTweetEvent{UserId: "author-1", TweetId: "tweet-1"}), s)
		require.NoError(t, err)
		key := *resp.(domain.Tweet).VideoKey
		require.NotEmpty(t, copies.copies["author-1/"+key].Frames, "the copy carries frames with the buyer's id")

		_, s = stream.NewLoopbackStream(own, buyerNode, event.PUBLIC_GET_SPONSORED_VIDEO)
		served, err := StreamGetSponsoredVideoHandler(streamer, testSignerKey, media, copies, users)(
			marshal(t, event.GetVideoEvent{UserId: "author-1", Key: key}), s)
		require.NoError(t, err)
		file := served.(event.GetVideoResponse).File
		author := domain.User{Id: "author-1", NodeId: own.String()}
		require.NoError(t, media_meta.VerifyForeignVideo(author, key, file), "the buyer's node takes the copy with frames")
		bought[buyerId] = file

		_, s = stream.NewLoopbackStream(own, buyerNode, event.PUBLIC_GET_SPONSORED_TWEET)
		again, err := StreamGetSponsoredTweetHandler(auth, testSignerKey, tweets, orders, media, copies, users, streamer, editor)(
			marshal(t, event.GetTweetEvent{UserId: "author-1", TweetId: "tweet-1"}), s)
		require.NoError(t, err)
		assert.Equal(t, copies.copies["author-1/"+key].Frames, copies.copies["author-1/"+*again.(domain.Tweet).VideoKey].Frames,
			"a second ask reuses the stored frames")
	}

	stripped, _, err := media_meta.SplitVideo(rawOf(t, bought["buyer-2"]))
	require.NoError(t, err)
	traced, err := StreamGetCopyBuyerHandler(auth, []ed25519.PrivateKey{testSignerKey}, tweets, orders, media, copies, editor)(
		marshal(t, event.GetCopyBuyerEvent{File: mp4DataURL(stripped), TweetId: "tweet-1"}), nil)
	require.NoError(t, err)
	resp := traced.(event.CopyBuyerResponse)
	assert.Equal(t, domain.ID("buyer-2"), resp.BuyerId, "frames name the buyer once the hidden order is gone")
	assert.True(t, resp.IsFrameMatch)
	assert.Positive(t, resp.FramesCount)

	_, rawOriginal, err := media_meta.SplitDataURI(string(original))
	require.NoError(t, err)
	unsold, _, err := media_meta.SplitVideo(rawOriginal)
	require.NoError(t, err)
	traced, err = StreamGetCopyBuyerHandler(auth, []ed25519.PrivateKey{testSignerKey}, tweets, orders, media, copies, editor)(
		marshal(t, event.GetCopyBuyerEvent{File: mp4DataURL(unsold), TweetId: "tweet-1"}), nil)
	require.NoError(t, err)
	assert.Equal(t, event.CopyBuyerResponse{}, traced, "the original names nobody")
}

func TestGetSponsoredImage_OnlyForItsBuyer(t *testing.T) {
	own, buyerNode, strangerNode := newTestPeerID(t), newTestPeerID(t), newTestPeerID(t)
	image, imageKey := imageWithMetadata(t, "author-1")
	media := newStubSponsoredMedia()
	media.images["author-1/"+imageKey] = domain.Base64Image(image)
	copies := newStubSponsoredMedia()
	copies.copies["author-1/copy-1"] = domain.MediaCopy{OriginalKey: imageKey, BuyerId: "buyer-1", EncryptedOrder: []byte("sealed")}
	users := stubSponsoredUsers{
		"buyer-1":    {Id: "buyer-1", NodeId: buyerNode.String()},
		"stranger-1": {Id: "stranger-1", NodeId: strangerNode.String()},
	}
	streamer := stubStreamer{nodeInfo: warpnet.NodeInfo{ID: own, OwnerId: "author-1"}}
	get := func(h warpnet.WarpHandlerFunc, key string, remote warpnet.WarpPeerID) (string, error) {
		_, s := stream.NewLoopbackStream(own, remote, event.PUBLIC_GET_SPONSORED_IMAGE)
		resp, err := h(marshal(t, event.GetImageEvent{UserId: "author-1", Key: key}), s)
		if err != nil {
			return "", err
		}
		return resp.(event.GetImageResponse).File, nil
	}

	h := StreamGetSponsoredImageHandler(streamer, testSignerKey, media, copies, users)
	copied, err := get(h, "copy-1", buyerNode)
	require.NoError(t, err)
	assert.NotEmpty(t, copied, "the buyer gets the copy")
	_, err = get(h, "copy-1", strangerNode)
	assert.ErrorIs(t, err, warpnet.ErrForeignAuthor, "someone else who knows the key gets nothing")
	_, err = get(h, "copy-1", newTestPeerID(t))
	assert.ErrorIs(t, err, warpnet.ErrForeignAuthor, "an unknown node gets nothing")
	_, err = get(h, imageKey, buyerNode)
	assert.ErrorIs(t, err, database.ErrMediaNotFound, "the route gives no originals")

	served, err := get(StreamGetImageHandler(streamer, media, users, &stubImageHashes{}), "copy-1", buyerNode)
	require.NoError(t, err)
	assert.Empty(t, served, "the image route gives no copies")
}

func TestGetSponsoredImage_OnTheBuyersNode(t *testing.T) {
	own := newTestPeerID(t)
	image, _ := imageWithMetadata(t, "author-1")
	copied, err := media_meta.BuildImageCopy(image, domain.MediaCopy{EncryptedOrder: []byte("sealed")}, media_meta.Metadata{})
	require.NoError(t, err)
	copyKey := media_meta.BuildContentKey(copied)
	users := stubSponsoredUsers{"author-1": {Id: "author-1", NodeId: testSignerID.String()}}
	var asked []stream.WarpRoute
	answer := image
	streamer := stubStreamer{
		nodeInfo: warpnet.NodeInfo{ID: own, OwnerId: "buyer-1"},
		genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			assert.Equal(t, testSignerID.String(), nodeId)
			asked = append(asked, path)
			return json.Marshal(event.GetImageResponse{File: answer})
		},
	}
	copies := newStubSponsoredMedia()
	h := StreamGetSponsoredImageHandler(streamer, testSignerKey, newStubSponsoredMedia(), copies, users)
	get := func(remote warpnet.WarpPeerID) string {
		_, s := stream.NewLoopbackStream(own, remote, event.PUBLIC_GET_SPONSORED_IMAGE)
		resp, err := h(marshal(t, event.GetImageEvent{UserId: "author-1", Key: copyKey}), s)
		require.NoError(t, err)
		return resp.(event.GetImageResponse).File
	}

	assert.Empty(t, get(own), "a file that is not the copy is refused")
	assert.Empty(t, copies.images, "a refused file is not kept")

	answer, asked = copied, nil
	assert.Equal(t, copied, get(own), "the buyer gets the copy from the author's node")
	assert.Equal(t, []stream.WarpRoute{event.PUBLIC_GET_SPONSORED_IMAGE}, asked)
	assert.Equal(t, domain.Base64Image(copied), copies.images["author-1/"+copyKey], "the buyer's node keeps the copy")

	asked = nil
	assert.Equal(t, copied, get(own))
	assert.Empty(t, asked, "a kept copy needs no author")

	assert.Empty(t, get(newTestPeerID(t)), "a buyer never passes the copy on")
	assert.Empty(t, asked)
}

func TestStreamGetCopyBuyerHandler_UnmarkedFile(t *testing.T) {
	image, _ := imageWithMetadata(t, "author-1")
	h := StreamGetCopyBuyerHandler(stubAuth{}, []ed25519.PrivateKey{testSignerKey}, stubTweetRepo{}, stubOrders{}, newStubSponsoredMedia(), newStubSponsoredMedia(), stubVideoEditor{})

	resp, err := h(marshal(t, event.GetCopyBuyerEvent{File: image}), nil)
	require.NoError(t, err)
	assert.Equal(t, event.CopyBuyerResponse{}, resp, "the original names no buyer")

	sealed, err := security.EncryptAES([]byte(`{"buyer_id":"buyer-1"}`), testIdentityKey(t))
	require.NoError(t, err)
	foreign, err := media_meta.BuildImageCopy(image, domain.MediaCopy{EncryptedOrder: sealed}, media_meta.Metadata{})
	require.NoError(t, err)
	_, err = h(marshal(t, event.GetCopyBuyerEvent{File: foreign}), nil)
	assert.EqualError(t, err, "sponsored buyer: this node did not sell the copy")
}

func TestSponsoredCopy_NamesItsBuyerByPixels(t *testing.T) {
	own := testSignerID
	photo, photoKey := photoWithMetadata(t, "author-1")
	media := newStubSponsoredMedia()
	media.images["author-1/"+photoKey] = domain.Base64Image(photo)
	copies := newStubSponsoredMedia()
	full := domain.Tweet{Id: "tweet-1", UserId: "author-1", Text: "paid", ImageKeys: []string{photoKey}, Price: sponsoredPrice()}
	tweets := stubTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) { return full, nil }}
	soldAt := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	orders := stubOrders{}
	users := stubSponsoredUsers{}
	auth := stubAuth{owner: domain.Owner{UserId: "author-1"}}
	streamer := stubStreamer{nodeInfo: warpnet.NodeInfo{ID: own, OwnerId: "author-1"}}

	served := map[string]string{}
	for _, buyerId := range []string{"buyer-1", "buyer-2"} {
		buyerNode := newTestPeerID(t)
		users[buyerId] = domain.User{Id: buyerId, Username: buyerId, NodeId: buyerNode.String()}
		orders["tweet-1/"+buyerId] = domain.Order{
			TweetId: "tweet-1", AuthorId: "author-1", BuyerId: buyerId, Nonce: buyerId, TxId: "tx-" + buyerId, Confirmed: true, CreatedAt: soldAt,
		}
		_, s := stream.NewLoopbackStream(own, buyerNode, event.PUBLIC_GET_SPONSORED_TWEET)
		bought, err := StreamGetSponsoredTweetHandler(auth, testSignerKey, tweets, orders, media, copies, users, streamer, stubVideoEditor{})(
			marshal(t, event.GetTweetEvent{UserId: "author-1", TweetId: "tweet-1"}), s)
		require.NoError(t, err)
		_, s = stream.NewLoopbackStream(own, buyerNode, event.PUBLIC_GET_SPONSORED_IMAGE)
		img, err := StreamGetSponsoredImageHandler(streamer, testSignerKey, media, copies, users)(
			marshal(t, event.GetImageEvent{UserId: "author-1", Key: bought.(domain.Tweet).ImageKeys[0]}), s)
		require.NoError(t, err)
		served[buyerId] = img.(event.GetImageResponse).File
	}

	decoded, err := jpeg.Decode(bytes.NewReader(rawOf(t, served["buyer-2"])))
	require.NoError(t, err)
	var clipboard bytes.Buffer
	require.NoError(t, png.Encode(&clipboard, decoded))
	pasted := "data:image/png;base64," + base64.StdEncoding.EncodeToString(clipboard.Bytes())

	traceBuyer := StreamGetCopyBuyerHandler(auth, []ed25519.PrivateKey{testSignerKey}, tweets, orders, media, copies, stubVideoEditor{})
	resp, err := traceBuyer(marshal(t, event.GetCopyBuyerEvent{File: pasted}), nil)
	require.NoError(t, err)
	assert.Equal(t, event.CopyBuyerResponse{}, resp, "without the tweet there is no original to compare the pixels with")

	resp, err = traceBuyer(marshal(t, event.GetCopyBuyerEvent{File: pasted, TweetId: "tweet-1"}), nil)
	require.NoError(t, err)
	traced := resp.(event.CopyBuyerResponse)
	assert.True(t, traced.IsPixelMatch, "a copied image has no metadata, only pixels")
	assert.GreaterOrEqual(t, traced.PixelScore, float64(media_meta.MinPixelMarkScore))
	traced.IsPixelMatch, traced.PixelScore = false, 0
	sold := orders["tweet-1/buyer-2"]
	assert.Equal(t, event.CopyBuyerResponse{
		TweetId: "tweet-1", BuyerId: "buyer-2", OrderId: sold.ID(), TxId: "tx-buyer-2", SoldAt: soldAt, DailyOrdersCount: 1,
	}, traced)

	newKey := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	resp, err = StreamGetCopyBuyerHandler(auth, []ed25519.PrivateKey{newKey, testSignerKey}, tweets, orders, media, copies, stubVideoEditor{})(
		marshal(t, event.GetCopyBuyerEvent{File: pasted, TweetId: "tweet-1"}), nil)
	require.NoError(t, err)
	assert.Equal(t, "buyer-2", resp.(event.CopyBuyerResponse).BuyerId, "pixels marked before a new login are still matched")

	var screenshot bytes.Buffer
	require.NoError(t, png.Encode(&screenshot, turnRight(decoded)))
	resp, err = traceBuyer(marshal(t, event.GetCopyBuyerEvent{
		File: "data:image/png;base64," + base64.StdEncoding.EncodeToString(screenshot.Bytes()), TweetId: "tweet-1",
	}), nil)
	require.NoError(t, err)
	traced = resp.(event.CopyBuyerResponse)
	assert.True(t, traced.IsPixelMatch, "a turned paste is matched by its pixels")
	assert.Equal(t, "buyer-2", traced.BuyerId, "a turned paste names its buyer")
	assert.GreaterOrEqual(t, traced.PixelScore, float64(media_meta.MinPixelMarkScore))
}

func turnRight(img image.Image) *image.RGBA {
	bounds := img.Bounds()
	turned := image.NewRGBA(image.Rect(0, 0, bounds.Dy(), bounds.Dx()))
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			turned.Set(bounds.Max.Y-1-y, x-bounds.Min.X, img.At(x, y))
		}
	}
	return turned
}

func photoWithMetadata(t *testing.T, ownerId string) (file, key string) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 512, 342))
	for y := range 342 {
		for x := range 512 {
			v := uint8(128 + 60*math.Sin(float64(x)/41) + 30*math.Cos(float64(y)/23))
			img.Set(x, y, color.RGBA{R: v, G: 255 - v, B: uint8(x / 2), A: 0xff})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))

	metadata, err := media_meta.BuildMetadata(signingInformer{ownerId}.NodeInfo(), testSignerKey, ownerOf(ownerId), "")
	require.NoError(t, err)
	signed, err := media_meta.SignUploadedImage("data:image/png;base64,"+base64.StdEncoding.EncodeToString(buf.Bytes()), metadata)
	require.NoError(t, err)
	return string(signed), contentKeyOf(string(signed))
}

func pixelsOf(t *testing.T, file string) []byte {
	t.Helper()
	decoded, err := jpeg.Decode(bytes.NewReader(rawOf(t, file)))
	require.NoError(t, err)
	canvas := image.NewRGBA(decoded.Bounds())
	draw.Draw(canvas, canvas.Bounds(), decoded, decoded.Bounds().Min, draw.Src)
	return canvas.Pix
}

type failingOrderCount struct{ stubOrders }

func (failingOrderCount) CountConfirmed(string, time.Time, time.Time) (int, error) {
	return 0, errors.New("db down")
}

func TestOrdersPaidAtOnceAreDeliveredAtTheHourlyLimitWhateverTheClaimOrder(t *testing.T) {
	for _, isReversed := range []bool{false, true} {
		orders := stubOrders{}
		paidAt := time.Now().Add(-time.Minute)
		var admitted int
		for i := range 2 * domain.OrderLimit {
			if isReversed {
				i = 2*domain.OrderLimit - 1 - i
			}
			o := domain.Order{TweetId: "tweet-" + strconv.Itoa(i), BuyerId: "buyer-1", CreatedAt: time.Now()}
			isAdmitted, err := admitPaidOrder(orders, &stubSponsoredWallet{}, domain.SponsoredSettings{}, o, domain.User{}, paidAt.Add(time.Duration(i)*time.Second))
			require.NoError(t, err)
			if isAdmitted {
				admitted++
				o.Confirmed = true
				require.NoError(t, orders.Save(o))
			}
		}
		assert.Equal(t, domain.OrderLimit, admitted, "isReversed=%v", isReversed)
	}
}

func TestAdmitPaidOrder(t *testing.T) {
	now := time.Now()
	demanding := domain.SponsoredSettings{MinStakeTRX: 500, ChangedAt: now.Add(-48 * time.Hour)}
	order := domain.Order{TweetId: "tweet-1", BuyerId: "buyer-1", BuyerNodeId: "buyer-node", Payer: testPayer}
	paidAt := now.Add(-time.Minute)

	t.Run("a buyer at the limit waits before its stake is looked up", func(t *testing.T) {
		w := &stubSponsoredWallet{staked: "0"}
		isAdmitted, err := admitPaidOrder(confirmedSales("buyer-1", domain.OrderLimit, now.Add(-30*time.Minute)), w, demanding, order, domain.User{}, paidAt)
		require.NoError(t, err, "waiting is not an error")
		assert.False(t, isAdmitted)
		assert.Empty(t, w.balances)
	})

	t.Run("orders confirmed within the last hour count", func(t *testing.T) {
		isAdmitted, err := admitPaidOrder(confirmedSales("buyer-1", domain.OrderLimit, time.Now().Add(-domain.OrderLimitWindow+time.Second)), &stubSponsoredWallet{}, domain.SponsoredSettings{}, order, domain.User{}, paidAt)
		require.NoError(t, err)
		assert.False(t, isAdmitted)
	})

	t.Run("orders confirmed over an hour ago free the limit", func(t *testing.T) {
		isAdmitted, err := admitPaidOrder(confirmedSales("buyer-1", domain.OrderLimit, now.Add(-domain.OrderLimitWindow-time.Second)), &stubSponsoredWallet{}, domain.SponsoredSettings{}, order, domain.User{}, paidAt)
		require.NoError(t, err)
		assert.True(t, isAdmitted)
	})

	t.Run("pending orders and other buyers' orders do not count", func(t *testing.T) {
		orders := stubOrders{}
		for i := range domain.OrderLimit {
			tweetId := "sold-" + strconv.Itoa(i)
			orders[tweetId+"/buyer-1"] = domain.Order{TweetId: tweetId, BuyerId: "buyer-1", CreatedAt: now}
			orders[tweetId+"/buyer-2"] = domain.Order{TweetId: tweetId, BuyerId: "buyer-2", Confirmed: true, CreatedAt: now}
		}
		isAdmitted, err := admitPaidOrder(orders, &stubSponsoredWallet{}, domain.SponsoredSettings{}, order, domain.User{}, paidAt)
		require.NoError(t, err)
		assert.True(t, isAdmitted)
	})

	t.Run("a buyer under the limit is held to the stake", func(t *testing.T) {
		w := &stubSponsoredWallet{staked: "0"}
		isAdmitted, err := admitPaidOrder(confirmedSales("buyer-1", domain.OrderLimit-1, now.Add(-30*time.Minute)), w, demanding, order, domain.User{}, paidAt)
		assert.EqualError(t, err, "order: the author sells only to buyers with at least 500 TRX on deposit")
		assert.False(t, isAdmitted)
		assert.Equal(t, []string{testPayer}, w.balances)
	})

	t.Run("a buyer under the limit with the stake is admitted", func(t *testing.T) {
		isAdmitted, err := admitPaidOrder(confirmedSales("buyer-1", domain.OrderLimit-1, now.Add(-30*time.Minute)), &stubSponsoredWallet{staked: "500000000"}, demanding, order, domain.User{}, paidAt)
		require.NoError(t, err)
		assert.True(t, isAdmitted)
	})

	t.Run("the stake is the one asked when the payment was made", func(t *testing.T) {
		enabled := domain.SponsoredSettings{MinStakeTRX: 500, ChangedAt: now.Add(-time.Hour)}
		isAdmitted, err := admitPaidOrder(stubOrders{}, &stubSponsoredWallet{staked: "0"}, enabled, order, domain.User{}, now.Add(-2*time.Hour))
		require.NoError(t, err, "paid before any stake was asked")
		assert.True(t, isAdmitted)

		isAdmitted, err = admitPaidOrder(stubOrders{}, &stubSponsoredWallet{staked: "0"}, enabled, order, domain.User{}, now)
		assert.Error(t, err, "paid once the stake rule had settled")
		assert.False(t, isAdmitted)
	})

	t.Run("no block time is judged as paid now", func(t *testing.T) {
		enabled := domain.SponsoredSettings{MinStakeTRX: 500, ChangedAt: now.Add(-time.Hour)}
		isAdmitted, err := admitPaidOrder(stubOrders{}, &stubSponsoredWallet{staked: "0"}, enabled, order, domain.User{}, time.Time{})
		assert.Error(t, err)
		assert.False(t, isAdmitted)
	})

	t.Run("a payer bound to another node is refused", func(t *testing.T) {
		orders := stubOrders{"tweet-0/buyer-0": {TweetId: "tweet-0", BuyerId: "buyer-0", BuyerNodeId: "other-node", Payer: testPayer, Confirmed: true, CreatedAt: now.Add(-48 * time.Hour)}}
		isAdmitted, err := admitPaidOrder(orders, &stubSponsoredWallet{staked: "500000000"}, demanding, order, domain.User{}, paidAt)
		assert.ErrorIs(t, err, ErrPayerTaken)
		assert.False(t, isAdmitted)
	})

	t.Run("a store failure is an error", func(t *testing.T) {
		w := &stubSponsoredWallet{staked: "500000000"}
		isAdmitted, err := admitPaidOrder(failingOrderCount{stubOrders{}}, w, demanding, order, domain.User{}, paidAt)
		assert.EqualError(t, err, "db down")
		assert.False(t, isAdmitted)
		assert.Empty(t, w.balances)
	})
}

type stubVideoEditor struct{}

func (stubVideoEditor) EncodeFrames([]byte, []int, []byte) ([]domain.VideoFrame, error) {
	return nil, video.ErrUnsupportedPlatform
}

func (stubVideoEditor) ScoreFrames([]byte, []byte, [][]domain.VideoFrame) ([]video.FrameMatch, error) {
	return nil, nil
}

func buildTestClip(t *testing.T) []byte {
	t.Helper()
	binary, err := ffmpeg.GetFFmpeg()
	if errors.Is(err, ffmpeg.ErrUnsupported) {
		t.Skip("no ffmpeg for this platform")
	}
	require.NoError(t, err)

	dir := t.TempDir()
	name := filepath.Join(dir, "ffmpeg")
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	require.NoError(t, os.WriteFile(name, binary, 0o700))
	for i := range 75 {
		img := image.NewRGBA(image.Rect(0, 0, 160, 90))
		for y := range 90 {
			for x := range 160 {
				v := uint8((x*7 + y*13 + i*5) % 256)
				if (x/16+y/16+i/4)%2 == 0 {
					v = 255 - v
				}
				img.Set(x, y, color.RGBA{R: v, G: uint8((x + i*3) % 256), B: uint8(y % 256), A: 255})
			}
		}
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, img))
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("frame%03d.png", i)), buf.Bytes(), 0o600))
	}
	clip := filepath.Join(dir, "clip.mp4")
	out, err := exec.Command(name, "-nostdin", "-loglevel", "error",
		"-framerate", "30", "-i", filepath.Join(dir, "frame%03d.png"),
		"-vf", "format=yuv420p", "-c:v", "libx264", "-crf", "28",
		"-x264-params", "keyint=5:min-keyint=5:scenecut=0:bframes=0", "-f", "mp4", "-y", clip,
	).CombinedOutput()
	require.NoError(t, err, string(out))
	b, err := os.ReadFile(clip)
	require.NoError(t, err)
	return b
}

func TestStreamGetOrdersHandler(t *testing.T) {
	owner := domain.Owner{UserId: "buyer-1"}
	bought := domain.Order{TweetId: "t1", BuyerId: "buyer-1", TxId: "tx", Confirmed: true}
	cases := []struct {
		name   string
		orders stubOrders
		want   []domain.Order
	}{
		{"no orders", stubOrders{}, []domain.Order{}},
		{"sold to someone else", stubOrders{"t1/buyer-2": {TweetId: "t1", BuyerId: "buyer-2", TxId: "tx", Confirmed: true}}, []domain.Order{}},
		{"own order", stubOrders{"t1/buyer-1": bought}, []domain.Order{bought}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp, err := StreamGetOrdersHandler(stubAuth{owner: owner}, c.orders)(nil, nil)
			require.NoError(t, err)
			require.Equal(t, event.SponsoredOrdersResponse{Orders: c.want}, resp)
		})
	}
}

func (stubSponsoredUsers) Update(string, domain.User) (domain.User, error) {
	return domain.User{}, errStubUpdate
}
