package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const authStateVersion = 4

type persistedUser struct {
	ID                       string              `json:"id"`
	Username                 string              `json:"username"`
	UsernameKey              string              `json:"usernameKey"`
	Role                     string              `json:"role"`
	PasswordHash             string              `json:"passwordHash"`
	AuthSource               string              `json:"authSource"`
	ExternalLogin            string              `json:"externalLogin,omitempty"`
	ExternalTenantID         string              `json:"externalTenantId,omitempty"`
	ExternalObjectID         string              `json:"externalObjectId,omitempty"`
	ExternalLinkedAt         time.Time           `json:"externalLinkedAt,omitzero"`
	AllOrganizations         bool                `json:"allOrganizations,omitempty"`
	OrganizationIDs          []string            `json:"organizationIds,omitempty"`
	LegacyOrganizations      []string            `json:"organizations,omitempty"`
	EncryptedTOTPSecret      string              `json:"encryptedTotpSecret,omitempty"`
	RecoveryCodeHashes       []string            `json:"recoveryCodeHashes,omitempty"`
	LastTOTPStep             uint64              `json:"lastTotpStep,omitempty"`
	Disabled                 bool                `json:"disabled,omitempty"`
	IsBootstrapAdministrator bool                `json:"isBootstrapAdministrator,omitempty"`
	APITokens                []persistedAPIToken `json:"apiTokens,omitempty"`
	CreatedAt                time.Time           `json:"createdAt"`
	UpdatedAt                time.Time           `json:"updatedAt"`
}

type persistentState struct {
	Version             int             `json:"version"`
	GuestOrganizationID string          `json:"guestOrganizationId,omitempty"`
	Users               []persistedUser `json:"users"`
	// ExternalSecretKey records that TOTP secrets are sealed with an operator
	// key that is not stored alongside the state.
	ExternalSecretKey bool `json:"externalSecretKey,omitempty"`

	// Retained only to decode and erase the version 3 Guest topology allowlist.
	LegacyGuestWorkspaceInitialized bool     `json:"guestWorkspaceInitialized,omitempty"`
	LegacyGuestTopologyIDs          []string `json:"guestTopologyIds,omitempty"`
}

func migratePersistentState(state *persistentState) (bool, error) {
	changed := false
	switch state.Version {
	case 1:
		for index := range state.Users {
			state.Users[index].AuthSource = AuthSourceLocal
		}
		state.Version = 2
		changed = true
	case 2:
	case 3:
		state.Version = authStateVersion
		changed = true
	case authStateVersion:
	default:
		return false, fmt.Errorf("auth: unsupported state version %d", state.Version)
	}
	return changed, nil
}

func retireLegacyGuestTopologyIDs(state *persistentState) bool {
	if !state.LegacyGuestWorkspaceInitialized && len(state.LegacyGuestTopologyIDs) == 0 {
		return false
	}
	state.LegacyGuestWorkspaceInitialized = false
	state.LegacyGuestTopologyIDs = nil
	return true
}

// boundSecretPrefix marks envelopes whose GCM associated data binds the
// ciphertext to its owning account, so a database writer cannot move one
// user's sealed TOTP secret onto another account. Unprefixed envelopes are the
// legacy unbound format; they still open and are resealed at startup.
const boundSecretPrefix = "v2."

func secretAssociatedData(owner string) []byte {
	return []byte("wiredraft-totp:" + owner)
}

func sealSecret(key []byte, value, owner string) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("creating secret cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("creating secret envelope: %w", err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generating secret nonce: %w", err)
	}
	sealed := aead.Seal(nonce, nonce, []byte(value), secretAssociatedData(owner))
	return boundSecretPrefix + base64.RawStdEncoding.EncodeToString(sealed), nil
}

func secretIsBound(encoded string) bool { return strings.HasPrefix(encoded, boundSecretPrefix) }

func openSecret(key []byte, encoded, owner string) (string, error) {
	var associatedData []byte
	if secretIsBound(encoded) {
		encoded = strings.TrimPrefix(encoded, boundSecretPrefix)
		associatedData = secretAssociatedData(owner)
	}
	sealed, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return "", errors.New("auth: invalid encrypted secret")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("creating secret cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("creating secret envelope: %w", err)
	}
	if len(sealed) < aead.NonceSize() {
		return "", errors.New("auth: encrypted secret is too short")
	}
	plaintext, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], associatedData)
	if err != nil {
		return "", errors.New("auth: decrypting secret failed")
	}
	return string(plaintext), nil
}

func clonePersistentState(state persistentState) persistentState {
	clone := state
	clone.Users = make([]persistedUser, len(state.Users))
	for index, user := range state.Users {
		user.OrganizationIDs = slices.Clone(user.OrganizationIDs)
		user.LegacyOrganizations = slices.Clone(user.LegacyOrganizations)
		user.RecoveryCodeHashes = slices.Clone(user.RecoveryCodeHashes)
		user.APITokens = slices.Clone(user.APITokens)
		clone.Users[index] = user
	}
	return clone
}
