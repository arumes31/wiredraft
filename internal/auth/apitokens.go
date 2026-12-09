package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
)

const (
	// APITokenPrefix marks WireDraft API tokens so leaked ones are recognizable.
	APITokenPrefix      = "wd_"
	maxAPITokensPerUser = 10
	maxAPITokenName     = 64
)

// ErrAPITokenLimit indicates that an account already holds the maximum number of tokens.
var ErrAPITokenLimit = errors.New("auth: api token limit reached")

// ErrInvalidAPITokenName indicates a missing or oversized token name.
var ErrInvalidAPITokenName = errors.New("auth: api token name must contain 1 to 64 characters")

// persistedAPIToken stores only a digest; the token is 256 random bits, so a
// plain SHA-256 is enough and keeps every request cheap.
type persistedAPIToken struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"createdAt"`
}

// APITokenView is a secret-free API token record.
type APITokenView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

func hashAPIToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// APITokens lists the tokens of one account.
func (m *Manager) APITokens(userID string) []APITokenView {
	m.mu.Lock()
	defer m.mu.Unlock()
	user, _ := m.userByIDLocked(userID)
	views := make([]APITokenView, 0, len(user.APITokens))
	for _, token := range user.APITokens {
		views = append(views, APITokenView{ID: token.ID, Name: token.Name, CreatedAt: token.CreatedAt})
	}
	return views
}

// CreateAPIToken issues a token that acts as the account. The secret is
// returned once and cannot be recovered later.
func (m *Manager) CreateAPIToken(ctx context.Context, userID, name string) (APITokenView, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxAPITokenName {
		return APITokenView{}, "", ErrInvalidAPITokenName
	}
	id, err := randomToken(12)
	if err != nil {
		return APITokenView{}, "", err
	}
	secret, err := randomToken(32)
	if err != nil {
		return APITokenView{}, "", err
	}
	secret = APITokenPrefix + secret
	m.mu.Lock()
	defer m.mu.Unlock()
	next := clonePersistentState(m.state)
	index := slices.IndexFunc(next.Users, func(user persistedUser) bool { return user.ID == userID })
	if index < 0 || next.Users[index].Disabled {
		return APITokenView{}, "", ErrNotFound
	}
	if len(next.Users[index].APITokens) >= maxAPITokensPerUser {
		return APITokenView{}, "", ErrAPITokenLimit
	}
	token := persistedAPIToken{ID: id, Name: name, Hash: hashAPIToken(secret), CreatedAt: m.now()}
	next.Users[index].APITokens = append(next.Users[index].APITokens, token)
	if err := m.commitLocked(ctx, next); err != nil {
		return APITokenView{}, "", err
	}
	return APITokenView{ID: token.ID, Name: token.Name, CreatedAt: token.CreatedAt}, secret, nil
}

// DeleteAPIToken revokes one token of an account.
func (m *Manager) DeleteAPIToken(ctx context.Context, userID, tokenID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := clonePersistentState(m.state)
	index := slices.IndexFunc(next.Users, func(user persistedUser) bool { return user.ID == userID })
	if index < 0 {
		return ErrNotFound
	}
	tokens := next.Users[index].APITokens
	position := slices.IndexFunc(tokens, func(token persistedAPIToken) bool { return token.ID == tokenID })
	if position < 0 {
		return ErrNotFound
	}
	next.Users[index].APITokens = slices.Delete(tokens, position, position+1)
	return m.commitLocked(ctx, next)
}

// APITokenPrincipal resolves a token to its account with the account's
// current role and organizations, so access changes apply immediately.
func (m *Manager) APITokenPrincipal(secret string) (Principal, bool) {
	if !strings.HasPrefix(secret, APITokenPrefix) {
		return Principal{}, false
	}
	hash := []byte(hashAPIToken(secret))
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, user := range m.state.Users {
		for _, token := range user.APITokens {
			if subtle.ConstantTimeCompare(hash, []byte(token.Hash)) != 1 {
				continue
			}
			if user.Disabled {
				return Principal{}, false
			}
			return Principal{
				UserID: user.ID, Username: user.Username, Role: user.Role,
				AllOrganizations: user.Role == RoleAdmin || user.AllOrganizations,
				OrganizationIDs:  slices.Clone(user.OrganizationIDs),
			}, true
		}
	}
	return Principal{}, false
}
