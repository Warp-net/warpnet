//nolint:all
package linked_account

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
)

func TestBuildCode(t *testing.T) {
	account := domain.LinkedAccount{Platform: BoostyPlatform, Username: "Jane"}
	code := BuildCode("node-1", account)
	if utf8.RuneCountInString(code) != codeLength {
		t.Fatalf("code %q has %d emoji, want %d", code, utf8.RuneCountInString(code), codeLength)
	}
	if again := BuildCode("node-1", domain.LinkedAccount{Platform: BoostyPlatform, Username: "jane"}); again != code {
		t.Fatalf("username case changed the code: %q != %q", again, code)
	}
	if other := BuildCode("node-2", account); other == code {
		t.Fatal("another node got the same code")
	}
	if other := BuildCode("node-1", domain.LinkedAccount{Platform: FanslyPlatform, Username: "jane"}); other == code {
		t.Fatal("another platform got the same code")
	}
	for _, r := range code {
		if !strings.ContainsRune(string(emojis), r) {
			t.Fatalf("code %q holds %q outside the alphabet", code, r)
		}
	}
}

func TestEmojisAreUnique(t *testing.T) {
	seen := map[rune]bool{}
	for _, r := range emojis {
		if seen[r] {
			t.Fatalf("emoji %q repeats", r)
		}
		seen[r] = true
	}
}

var boostyTitle atomic.Value

func boostyDescription(t *testing.T, lines ...string) []byte {
	t.Helper()
	type block struct {
		Type        string `json:"type"`
		Modificator string `json:"modificator"`
		Content     string `json:"content"`
	}
	var blocks []block
	for _, line := range lines {
		content, err := json.Marshal([]any{line, "unstyled", []any{}})
		if err != nil {
			t.Fatal(err)
		}
		blocks = append(blocks,
			block{Type: "text", Content: string(content)},
			block{Type: "text", Modificator: "BLOCK_END"},
		)
	}
	body, err := json.Marshal(map[string]any{"blogUrl": "jane", "title": boostyTitle.Load(), "description": blocks})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func newTestChecker(server *httptest.Server) *Checker {
	c := NewChecker()
	c.boostyBlogURL = server.URL + "/v1/blog/"
	c.fanslyAccountURL = server.URL + "/api/v1/account"
	c.telegramChannelURL = server.URL + "/s/"
	return c
}

func TestIsVerifiedBoosty(t *testing.T) {
	account := domain.LinkedAccount{Platform: BoostyPlatform, Username: "jane"}
	code := BuildCode("node-1", account)

	boostyTitle.Store("")
	var bio atomic.Value
	bio.Store([]string{"hello"})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/v1/blog/jane" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(boostyDescription(t, bio.Load().([]string)...))
	}))
	defer server.Close()
	c := newTestChecker(server)

	ok, err := c.IsVerified("node-1", account)
	if err != nil || ok {
		t.Fatalf("no code in bio: got %v, %v", ok, err)
	}

	bio.Store([]string{"hello", "flowers " + code + " here"})
	ok, err = c.IsVerified("node-1", account)
	if err != nil || !ok {
		t.Fatalf("code in bio: got %v, %v", ok, err)
	}

	bio.Store([]string{"hello"})
	before := requests.Load()
	ok, err = c.IsVerified("node-1", account)
	if err != nil || !ok || requests.Load() != before {
		t.Fatalf("verified account must come from cache: %v, %v, requests %d -> %d", ok, err, before, requests.Load())
	}

	ok, err = c.IsVerified("node-2", account)
	if err != nil || ok {
		t.Fatalf("another node's code: got %v, %v", ok, err)
	}

	_, err = c.IsVerified("node-1", domain.LinkedAccount{Platform: BoostyPlatform, Username: "nobody"})
	if err != ErrAccountNotFound {
		t.Fatalf("missing blog: got %v", err)
	}

	boostyTitle.Store(BuildCode("node-3", account))
	defer boostyTitle.Store("")
	ok, err = c.IsVerified("node-3", account)
	if err != nil || !ok {
		t.Fatalf("code in blog title: got %v, %v", ok, err)
	}
}

func TestIsVerifiedFansly(t *testing.T) {
	account := domain.LinkedAccount{Platform: FanslyPlatform, Username: "Jane"}
	code := BuildCode("node-1", account)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/account" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var response []map[string]string
		if strings.EqualFold(r.URL.Query().Get("usernames"), "jane") {
			response = append(response, map[string]string{"username": "jane", "displayName": "Jane", "about": "hi " + code})
		}
		if strings.EqualFold(r.URL.Query().Get("usernames"), "named") {
			response = append(response, map[string]string{"username": "named", "displayName": "Jane " + BuildCode("node-1", domain.LinkedAccount{Platform: FanslyPlatform, Username: "named"})})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "response": response})
	}))
	defer server.Close()
	c := newTestChecker(server)

	ok, err := c.IsVerified("node-1", account)
	if err != nil || !ok {
		t.Fatalf("code in about: got %v, %v", ok, err)
	}
	ok, err = c.IsVerified("node-1", domain.LinkedAccount{Platform: FanslyPlatform, Username: "named"})
	if err != nil || !ok {
		t.Fatalf("code in display name: got %v, %v", ok, err)
	}
	_, err = c.IsVerified("node-1", domain.LinkedAccount{Platform: FanslyPlatform, Username: "nobody"})
	if err != ErrAccountNotFound {
		t.Fatalf("missing account: got %v", err)
	}
}

func TestIsVerifiedTelegram(t *testing.T) {
	account := domain.LinkedAccount{Platform: TelegramPlatform, Username: "jane"}
	code := []rune(BuildCode("node-1", account))
	// Telegram wraps every emoji of a description in its own markup.
	var wrapped strings.Builder
	for _, r := range code {
		wrapped.WriteString(`<i class="emoji" style="background-image:url('x')"><b>` + string(r) + `</b></i>`)
	}
	named := BuildCode("node-1", domain.LinkedAccount{Platform: TelegramPlatform, Username: "named"})
	page := func(title, description string) string {
		return `<div class="tgme_channel_info_header_title"><span dir="auto">` + title + `</span></div>` +
			`<div class="tgme_channel_info_description">` + description + `</div>`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/s/jane":
			_, _ = w.Write([]byte(page("Jane &amp; Co", `Hi <a href="https://t.me/x">@x</a><br/>`+wrapped.String())))
		case "/s/named":
			_, _ = w.Write([]byte(page("Jane "+named, "")))
		case "/s/person":
			http.Redirect(w, r, "/person", http.StatusFound)
		default:
			_, _ = w.Write([]byte("<html>user page</html>"))
		}
	}))
	defer server.Close()
	c := newTestChecker(server)

	ok, err := c.IsVerified("node-1", account)
	if err != nil || !ok {
		t.Fatalf("code in description: got %v, %v", ok, err)
	}
	ok, err = c.IsVerified("node-1", domain.LinkedAccount{Platform: TelegramPlatform, Username: "named"})
	if err != nil || !ok {
		t.Fatalf("code in channel name: got %v, %v", ok, err)
	}
	ok, err = c.IsVerified("node-2", account)
	if err != nil || ok {
		t.Fatalf("another node's code: got %v, %v", ok, err)
	}
	_, err = c.IsVerified("node-1", domain.LinkedAccount{Platform: TelegramPlatform, Username: "person"})
	if err != ErrAccountNotFound {
		t.Fatalf("not a channel: got %v", err)
	}
}

func TestIsVerifiedRejectsInput(t *testing.T) {
	c := NewChecker()
	cases := []struct {
		name    string
		account domain.LinkedAccount
		want    error
	}{
		{"unknown platform", domain.LinkedAccount{Platform: "onlyfans", Username: "jane"}, ErrUnknownPlatform},
		{"empty username", domain.LinkedAccount{Platform: BoostyPlatform}, ErrInvalidUsername},
		{"path in username", domain.LinkedAccount{Platform: BoostyPlatform, Username: "../user"}, ErrInvalidUsername},
		{"query in username", domain.LinkedAccount{Platform: FanslyPlatform, Username: "a&b=c"}, ErrInvalidUsername},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := c.IsVerified("node-1", tc.account); err != tc.want {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestIsVerifiedUnexpectedStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	_, err := newTestChecker(server).IsVerified("node-1", domain.LinkedAccount{Platform: BoostyPlatform, Username: "jane"})
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("got %v", err)
	}
}

func TestIsVerifiedTooManyRequests(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	_, err := newTestChecker(server).IsVerified("node-1", domain.LinkedAccount{Platform: FanslyPlatform, Username: "jane"})
	if err != ErrTooManyRequests {
		t.Fatalf("got %v", err)
	}
}
