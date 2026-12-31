/*

Warpnet - Decentralized Social Network
Copyright (C) 2025 Vadim Filin, https://github.com/Warp-net,
<github.com.mecdy@passmail.net>

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.

WarpNet is provided “as is” without warranty of any kind, either expressed or implied.
Use at your own risk. The maintainers shall not be liable for any damages or data loss
resulting from the use or misuse of this software.
*/

// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"github.com/Warp-net/warpnet/security"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/oklog/ulid/v2"
	log "github.com/sirupsen/logrus"
)

type authError string

func (e authError) Error() string {
	return string(e)
}

// defaultUsername is the public name of a new profile: the login is half of the
// database and identity key secret, so it never becomes the profile name.
const defaultUsername = "Anonymous"

type UserPersistencyLayer interface {
	Create(user domain.User) (domain.User, error)
	Get(userId string) (domain.User, error)
	Update(userId string, newUser domain.User) (domain.User, error)
	UpdateNodeId(userId, oldNodeId string, user domain.User) (domain.User, error)
}

type AuthPersistencyLayer interface {
	Authenticate(login, password string) error
	RestoreAccess(phrase, login, password string) error
	ChangePassword(login, password, newLogin, newPassword string) error
	GetRecoveryPhrase(login, password string) (string, error)
	GetNodeIdChanges() ([]domain.NodeIdChange, error)
	SetNodeIdChanges(chain []domain.NodeIdChange) error
	GetCancelKey() (ed25519.PrivateKey, error)
	GetFirstNodePrivateKey() ed25519.PrivateKey
	ListNodePrivateKeys() []ed25519.PrivateKey
	DeriveNodePrivateKey() (ed25519.PrivateKey, error)
	ListOldDerivedNodePrivateKeys() ([]ed25519.PrivateKey, error)
	IsOldNodeId(login, password string) (bool, error)
	IsSignUp() bool
	SetNodePrivateKey(key ed25519.PrivateKey) error
	SessionToken() string
	GetOwner() domain.Owner
	SetOwner(domain.Owner) (domain.Owner, error)
	PrivateKey() ed25519.PrivateKey
	Logout()
}

type UserIdentity interface {
	UpdateNodeId(user domain.User) (domain.User, error)
}

type AuthService struct {
	ctx             context.Context
	isAuthenticated *atomic.Bool
	userPersistence UserPersistencyLayer
	authPersistence AuthPersistencyLayer
	authReady       chan domain.AuthNodeInfo
	identity        UserIdentity
}

func NewAuthService(
	ctx context.Context,
	authRepo AuthPersistencyLayer,
	userRepo UserPersistencyLayer,
	authReady chan domain.AuthNodeInfo,
) *AuthService {
	return &AuthService{
		ctx,
		new(atomic.Bool),
		userRepo,
		authRepo,
		authReady,
		identity.NewIdentity(userRepo),
	}
}

func (as *AuthService) Storage() AuthPersistencyLayer {
	return as.authPersistence
}

func (as *AuthService) PrivateKey() ed25519.PrivateKey {
	return as.authPersistence.PrivateKey()
}

func (as *AuthService) IsAuthenticated() bool {
	return as.isAuthenticated.Load()
}

func (as *AuthService) AuthLogin(message event.LoginEvent, psk security.PSK) (authInfo event.LoginResponse, err error) {
	log.Infoln("authenticating user")

	message.Password = strings.TrimSpace(message.Password)
	message.NewPassword = strings.TrimSpace(message.NewPassword)

	if err := validatePassword(message.Password); err != nil {
		return authInfo, err
	}

	login := message.Username
	isRestore := message.RecoveryPhrase != "" || message.IsRestore
	// only a pair the user picks now is checked: an old one must still log in
	isChange := message.NewLogin != "" || message.NewPassword != ""
	isNewPair := message.RecoveryPhrase != "" || (!isRestore && !isChange && as.authPersistence.IsSignUp())
	if isNewPair && security.IsEasyToGuess(login, message.Password) {
		return authInfo, errPasswordEasyToGuess
	}
	switch {
	case isRestore:
		err = as.authPersistence.RestoreAccess(message.RecoveryPhrase, login, message.Password)
	case isChange:
		if err = validatePassword(message.NewPassword); err != nil {
			return authInfo, err
		}
		if security.IsEasyToGuess(message.NewLogin, message.NewPassword) {
			return authInfo, errPasswordEasyToGuess
		}
		err = as.authPersistence.ChangePassword(login, message.Password, message.NewLogin, message.NewPassword)
	default:
		err = as.authPersistence.Authenticate(login, message.Password)
	}
	if err != nil {
		log.Errorf("authentication failed: %v", err)
		return authInfo, fmt.Errorf("authentication failed: %w", err)
	}

	hexPSK := hex.EncodeToString(psk)
	token := as.authPersistence.SessionToken()
	owner := as.authPersistence.GetOwner()

	cancelKey, err := as.authPersistence.GetCancelKey()
	if err != nil {
		return authInfo, fmt.Errorf("get cancel key: %w", err)
	}
	chain, signErr := as.authPersistence.GetNodeIdChanges()
	if signErr == nil && owner.UserId != "" {
		history := as.authPersistence.ListNodePrivateKeys()
		slices.Reverse(history)
		var extended identity.Chain
		if extended, signErr = identity.Chain(chain).Extend(owner.UserId, cancelKey, history...); signErr == nil && len(extended) > len(chain) {
			signErr = as.authPersistence.SetNodeIdChanges(extended)
		}
	}
	if signErr != nil {
		log.Errorf("auth: sign NodeId changes: %v", signErr)
	}

	var user domain.User
	isRestoring := owner.UserId == "" && owner.Login != ""
	isSignUp := owner.UserId == "" && owner.Login == ""
	if isSignUp {
		id := ulid.Make().String()
		log.Infoln("creating new user:", id)
		owner, err = as.authPersistence.SetOwner(domain.Owner{
			CreatedAt:       time.Now(),
			Login:           login,
			UserId:          id,
			RedundantUserID: id,
		})
		if err != nil {
			log.Errorf("new owner creation failed: %v", err)
			return authInfo, fmt.Errorf("create owner: %w", err)
		}
		user, err = as.userPersistence.Create(domain.User{
			CreatedAt:     owner.CreatedAt,
			Id:            id,
			Username:      defaultUsername,
			RoundTripTime: math.MaxInt64, // put your user at the end of a who-to-follow list
		})
		if err != nil {
			return authInfo, fmt.Errorf("new user creation failed: %w", err)
		}
		log.Infof(
			"auth: user created: id: %s, name: '%s', node_id: %s, created_at: %s, latency: %d",
			user.Id,
			user.Username,
			user.NodeId,
			user.CreatedAt,
			user.RoundTripTime,
		)
	}

	var phrase string
	if message.RecoveryPhrase != "" || (isSignUp && message.IsRecoverable) {
		if phrase, err = as.authPersistence.GetRecoveryPhrase(login, message.Password); err != nil {
			return authInfo, fmt.Errorf("get recovery phrase: %w", err)
		}
	}

	as.authReady <- domain.AuthNodeInfo{
		UserId: owner.UserId,
		Token:  token,
		PSK:    hexPSK,
	}

	select {
	case <-as.ctx.Done():
		log.Errorln("node startup cancelled")
		return authInfo, as.ctx.Err()
	case authInfo = <-as.authReady:
		if authInfo.ID == "" {
			panic("auth: node id is missing")
		}

		user.Id = owner.UserId
		user.CreatedAt = owner.CreatedAt
		user.RoundTripTime = math.MaxInt64 // put your own user at the end of a who-to-follow list
		user.NodeId = authInfo.ID
		owner.NodeId = authInfo.ID
		// After a new login and password the node is a new one: the chain lets
		// the user record, here and on peers, follow it.
		if user.NodeIdChanges, err = as.authPersistence.GetNodeIdChanges(); err != nil {
			log.Errorf("auth: read NodeId changes: %v", err)
		}
		// Before any change the user record tells this device's cancel key; after
		// one, each change tells the next.
		if err == nil && len(user.NodeIdChanges) == 0 {
			user.CancelKey = cancelKey.Public().(ed25519.PublicKey)
		}
		if owner.Login == "" {
			owner.Login = login // an older record lacks it; later it only salts the wallet, so a new login keeps it
		}

		log.Infof(
			"auth: user authenticated: id: %s, node_id: %s, created_at: %s, latency: %d",
			user.Id,
			user.NodeId,
			user.CreatedAt,
			user.RoundTripTime,
		)
	}

	if _, err = as.authPersistence.SetOwner(owner); err != nil {
		log.Errorf("owner update failed: %v", err)
	}
	if isRestoring {
		log.Infoln("auth: restoring: the node looks for its account on peers")
	} else {
		if _, err := as.identity.UpdateNodeId(user); err != nil {
			log.Errorf("auth: update own NodeId: %v", err)
		}
		updatedUser, err := as.userPersistence.Update(user.Id, user)
		if err != nil {
			log.Errorf("user update failed: %v", err)
		}
		log.Infof(
			"auth: user updated: id: %s, name: '%s', node_id: %s, updated_at: %s, latency: %d",
			updatedUser.Id,
			updatedUser.Username,
			updatedUser.NodeId,
			updatedUser.UpdatedAt,
			updatedUser.RoundTripTime,
		)
	}

	as.isAuthenticated.Store(true)
	authInfo.RecoveryPhrase = phrase
	return event.LoginResponse(authInfo), nil
}

func (as *AuthService) AuthLogout() {
	as.authPersistence.Logout()
}

// Reset clears the authenticated flag once the member app has logged out.
func (as *AuthService) Reset() {
	as.isAuthenticated.Store(false)
}

const (
	minPasswordLength = 8
	maxPasswordLength = 32

	errEmptyPassword             authError = "empty password"
	errMinPasswordLength         authError = "password must be at least 8 characters"
	errMaxPasswordLength         authError = "password must be at least 32 characters"
	errPasswordUpperCaseRequired authError = "password must have at least one uppercase letter"
	errPasswordLowerCaseRequired authError = "password must have at least one lowercase letter"
	errPasswordDigitRequired     authError = "password must have at least one digit"
	errPasswordSpecialRequired   authError = "password must have at least one special character"
	errPasswordEasyToGuess       authError = "the password is easy to guess: take several words that have nothing to do with each other, or random characters"
)

func validatePassword(pw string) error {
	if pw == "" {
		return errEmptyPassword
	}
	if len(pw) < minPasswordLength {
		return errMinPasswordLength
	}
	if len(pw) > maxPasswordLength {
		return errMaxPasswordLength
	}

	var (
		hasUpper   = regexp.MustCompile(`[A-Z]`).MatchString
		hasLower   = regexp.MustCompile(`[a-z]`).MatchString
		hasNumber  = regexp.MustCompile(`[0-9]`).MatchString
		hasSpecial = regexp.MustCompile(`[\W_]`).MatchString
	)

	switch {
	case !hasUpper(pw):
		return errPasswordUpperCaseRequired
	case !hasLower(pw):
		return errPasswordLowerCaseRequired
	case !hasNumber(pw):
		return errPasswordDigitRequired
	case !hasSpecial(pw):
		return errPasswordSpecialRequired
	}
	return nil
}
