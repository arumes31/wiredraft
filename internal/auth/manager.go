package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	sessionLifetime    = 8 * time.Hour
	challengeLifetime  = 5 * time.Minute
	loginAttemptWindow = 5 * time.Minute
	maxLoginAttempts   = 5
	maxChallengeTries  = 5
	bootstrapAdminID   = "bootstrap-admin"

	// Second-factor failures are counted per account, independently of the
	// password step, and every maxChallengeTries failures lock the account's
	// second factor for an exponentially growing period.
	secondFactorLockout    = time.Minute
	maxSecondFactorLockout = time.Hour
	secondFactorFailureTTL = 24 * time.Hour

	// Guest sessions require no credentials, so both their total number and
	// their creation rate per client are bounded unless configured otherwise.
	defaultMaxGuestSessions        = 1024
	defaultMaxGuestSessionsPerHost = 10
	// guestLiveSessionsPerHostFactor bounds the live Guest sessions of one client
	// network to this many times its 5-minute creation budget. Sessions live for
	// hours, so the creation rate alone would let a few clients hold every slot;
	// the headroom keeps offices behind one NAT address working.
	guestLiveSessionsPerHostFactor = 4

	// Expired state is swept at most once per interval; lookups check expiry
	// individually so a sweep is never required for correctness.
	pruneInterval = time.Minute
	// guestCapPruneInterval throttles the early sweep a full Guest cap triggers.
	guestCapPruneInterval = time.Second
)

type secondFactorState struct {
	Failures    int
	LastFailure time.Time
	LockedUntil time.Time
}

type loginAttempt struct {
	StartedAt time.Time
	Failures  int
	InFlight  int
}

type pendingChallenge struct {
	Token        string
	UserID       string
	SetupSecret  string
	Enrollment   *Enrollment
	ExpiresAt    time.Time
	FailedChecks int
}

// Manager owns persistent accounts and ephemeral authentication state.
type Manager struct {
	mu                sync.Mutex
	state             persistentState
	saveState         func(context.Context, persistentState) error
	encryptionKey     []byte
	organizations     organizationCatalog
	guestOrganization string
	guestEnabled      bool
	cookieSecure      bool
	trustedProxies    []netip.Prefix
	maxGuestSessions  int
	maxGuestPerHost   int
	dummyPasswordHash string
	sessions          map[string]Session
	challenges        map[string]pendingChallenge
	loginAttempts     map[string]loginAttempt
	secondFactor      map[string]secondFactorState
	lastPrune         time.Time
	now               func() time.Time

	// guestSessions counts Guest entries in sessions so the global cap check
	// does not rescan every session; it changes only via store/deleteSession.
	guestSessions int
	// guestSessionsByHost counts live Guest sessions per client network.
	guestSessionsByHost map[string]int
}

// NewMemory creates a manager whose accounts live only in memory and are lost
// on exit; production uses NewPostgres.
func NewMemory(config Config, organizations []OrganizationRef) (*Manager, error) {
	return newMemoryManager(persistentState{Version: authStateVersion, Users: []persistedUser{}}, config, organizations)
}

// newMemoryManager opens decoded state with the startup checks of NewPostgres.
func newMemoryManager(state persistentState, config Config, organizations []OrganizationRef) (*Manager, error) {
	config.AdminUsername = strings.TrimSpace(config.AdminUsername)
	if config.AdminUsername == "" {
		return nil, errors.New("auth: bootstrap administrator username is required")
	}
	if err := validatePassword(config.AdminPassword); err != nil {
		return nil, fmt.Errorf("bootstrap administrator password: %w", err)
	}
	catalog, err := newOrganizationCatalog(organizations)
	if err != nil {
		return nil, err
	}
	encryptionKey := make([]byte, 32)
	if _, err := rand.Read(encryptionKey); err != nil {
		return nil, fmt.Errorf("generating authentication encryption key: %w", err)
	}
	if _, err := migrateOrganizationAssignments(&state, catalog); err != nil {
		return nil, err
	}
	if _, err := migrateGuestOrganization(&state, catalog, config.GuestEnabled); err != nil {
		return nil, err
	}
	retireLegacyGuestTopologyIDs(&state)
	if err := validatePersistentState(state, encryptionKey, catalog); err != nil {
		return nil, err
	}
	manager := newManager(state, encryptionKey, config, catalog, func(ctx context.Context, _ persistentState) error {
		return ctx.Err() // a cancelled request fails to save, as it would against PostgreSQL
	})
	if err := manager.preparePasswordComparison(); err != nil {
		return nil, err
	}
	if err := manager.bootstrap(context.Background(), config); err != nil {
		return nil, err
	}
	return manager, nil
}

func newManager(
	state persistentState,
	encryptionKey []byte,
	config Config,
	organizations organizationCatalog,
	saveState func(context.Context, persistentState) error,
) *Manager {
	return &Manager{
		state:             state,
		saveState:         saveState,
		encryptionKey:     encryptionKey,
		organizations:     organizations,
		guestOrganization: state.GuestOrganizationID,
		guestEnabled:      config.GuestEnabled,
		cookieSecure:      config.CookieSecure,
		trustedProxies:    slices.Clone(config.TrustedProxies),
		maxGuestSessions:  positiveOr(config.MaxGuestSessions, defaultMaxGuestSessions),
		maxGuestPerHost:   positiveOr(config.MaxGuestSessionsPerClient, defaultMaxGuestSessionsPerHost),
		sessions:          make(map[string]Session),
		challenges:        make(map[string]pendingChallenge),
		loginAttempts:     make(map[string]loginAttempt),
		secondFactor:      make(map[string]secondFactorState),
		now:               func() time.Time { return time.Now().UTC() },
	}
}

func (m *Manager) preparePasswordComparison() error {
	dummyPassword, err := randomToken(24)
	if err != nil {
		return err
	}
	dummyHash, err := hashPassword(dummyPassword)
	if err != nil {
		return fmt.Errorf("preparing password comparison: %w", err)
	}
	m.dummyPasswordHash = dummyHash
	return nil
}

func (m *Manager) bootstrap(ctx context.Context, config Config) error {
	if err := validateUsername(config.AdminUsername); err != nil {
		return fmt.Errorf("bootstrap administrator username: %w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := clonePersistentState(m.state)
	changed := false
	usernameKey := normalizeUsername(config.AdminUsername)
	for _, user := range next.Users {
		if user.UsernameKey == usernameKey && user.ID != bootstrapAdminID {
			return errors.New("auth: bootstrap administrator username conflicts with another account")
		}
	}
	adminIndex := slices.IndexFunc(next.Users, func(user persistedUser) bool {
		return user.ID == bootstrapAdminID || user.IsBootstrapAdministrator
	})
	now := m.now()
	if adminIndex < 0 {
		passwordHash, err := hashPassword(config.AdminPassword)
		if err != nil {
			return fmt.Errorf("hashing bootstrap administrator password: %w", err)
		}
		admin := persistedUser{
			ID: bootstrapAdminID, Username: config.AdminUsername, UsernameKey: usernameKey,
			Role: RoleAdmin, AllOrganizations: true, PasswordHash: passwordHash,
			AuthSource: AuthSourceLocal, IsBootstrapAdministrator: true,
			CreatedAt: now, UpdatedAt: now,
		}
		next.Users = append(next.Users, admin)
		adminIndex = len(next.Users) - 1
		changed = true
	} else {
		admin := &next.Users[adminIndex]
		matches, err := comparePassword(admin.PasswordHash, config.AdminPassword)
		if err != nil {
			return fmt.Errorf("validating bootstrap administrator password: %w", err)
		}
		if !matches {
			admin.PasswordHash, err = hashPassword(config.AdminPassword)
			if err != nil {
				return fmt.Errorf("hashing bootstrap administrator password: %w", err)
			}
			changed = true
		}
		if admin.Username != config.AdminUsername || admin.UsernameKey != usernameKey || admin.Role != RoleAdmin ||
			!admin.AllOrganizations || len(admin.OrganizationIDs) != 0 || admin.Disabled {
			admin.Username = config.AdminUsername
			admin.UsernameKey = usernameKey
			admin.Role = RoleAdmin
			admin.AllOrganizations = true
			admin.OrganizationIDs = nil
			admin.Disabled = false
			changed = true
		}
		if !admin.IsBootstrapAdministrator || admin.AuthSource != AuthSourceLocal {
			admin.IsBootstrapAdministrator = true
			admin.AuthSource = AuthSourceLocal
			changed = true
		}
		if changed {
			admin.UpdatedAt = now
		}
	}
	if strings.TrimSpace(config.AdminTOTPSecret) != "" {
		secret, err := validateTOTPSecret(config.AdminTOTPSecret)
		if err != nil {
			return fmt.Errorf("bootstrap administrator totp secret: %w", err)
		}
		admin := &next.Users[adminIndex]
		current := ""
		if admin.EncryptedTOTPSecret != "" {
			current, err = openSecret(m.encryptionKey, admin.EncryptedTOTPSecret, admin.ID)
			if err != nil {
				return fmt.Errorf("opening bootstrap administrator totp secret: %w", err)
			}
		}
		if current != secret {
			admin.EncryptedTOTPSecret, err = sealSecret(m.encryptionKey, secret, admin.ID)
			if err != nil {
				return err
			}
			admin.RecoveryCodeHashes = nil
			admin.LastTOTPStep = 0
			admin.UpdatedAt = now
			changed = true
		}
	}
	for index := range next.Users {
		user := &next.Users[index]
		if user.EncryptedTOTPSecret == "" || secretIsBound(user.EncryptedTOTPSecret) {
			continue
		}
		secret, err := openSecret(m.encryptionKey, user.EncryptedTOTPSecret, user.ID)
		if err != nil {
			return fmt.Errorf("opening legacy totp secret: %w", err)
		}
		if user.EncryptedTOTPSecret, err = sealSecret(m.encryptionKey, secret, user.ID); err != nil {
			return err
		}
		changed = true
	}
	if !changed {
		return nil
	}
	return m.commitLocked(ctx, next)
}

// GuestEnabled reports whether the unauthenticated guest entry option is available.
func (m *Manager) GuestEnabled() bool { return m.guestEnabled }

// CookieSecure reports whether the session cookie must be HTTPS-only.
func (m *Manager) CookieSecure() bool { return m.cookieSecure }

// TrustedProxies returns the reverse-proxy networks whose forwarded client
// addresses are honored for authentication throttling.
func (m *Manager) TrustedProxies() []netip.Prefix { return slices.Clone(m.trustedProxies) }

// GuestOrganizationBinding returns the organization bound to the Guest
// workspace even while Guest access is disabled.
func (m *Manager) GuestOrganizationBinding() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.guestOrganization
}

// GuestOrganizationID returns the stable organization used for newly created
// Guest workspace topologies. It is empty when Guest access is disabled.
func (m *Manager) GuestOrganizationID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.guestEnabled {
		return ""
	}
	return m.guestOrganization
}

// ShareLinksServed reports whether anonymous share links into an organization
// still work: links into the Guest workspace stop while Guest access is off.
func (m *Manager) ShareLinksServed(organizationID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.guestEnabled || m.guestOrganization == "" || organizationID != m.guestOrganization
}

// StartLogin validates the primary credential and issues a bounded second-factor challenge.
func (m *Manager) StartLogin(username, password, remote string) (LoginChallenge, error) {
	usernameKey := normalizeUsername(username)
	host := remoteHost(remote)
	attemptKey := "account|" + usernameKey + "|" + host
	ipKey := "ip|" + host
	attemptKeys := [...]string{attemptKey, ipKey}
	now := m.now()
	m.mu.Lock()
	m.pruneLocked(now)
	for _, key := range attemptKeys {
		attempt := m.activeLoginAttemptLocked(key, now)
		if attempt.Failures+attempt.InFlight >= maxLoginAttempts {
			m.mu.Unlock()
			return LoginChallenge{}, ErrRateLimited
		}
	}
	for _, key := range attemptKeys {
		m.reserveLoginAttemptLocked(key, now)
	}
	user, found := m.userByUsernameKeyLocked(usernameKey)
	passwordHash := m.dummyPasswordHash
	credentialShapeValid := len(password) > 0 && len(password) <= 1024
	if found && user.AuthSource == AuthSourceLocal && credentialShapeValid {
		passwordHash = user.PasswordHash
	}
	m.mu.Unlock()

	matches, err := comparePassword(passwordHash, password)
	if err != nil {
		m.mu.Lock()
		for _, key := range attemptKeys {
			m.finishLoginAttemptLocked(key, false)
		}
		m.mu.Unlock()
		return LoginChallenge{}, fmt.Errorf("comparing password: %w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !found || user.AuthSource != AuthSourceLocal || !credentialShapeValid || !matches || user.Disabled {
		for _, key := range attemptKeys {
			m.finishLoginAttemptLocked(key, true)
		}
		return LoginChallenge{}, ErrInvalidCredentials
	}
	current, stillExists := m.userByIDLocked(user.ID)
	if !stillExists || current.Disabled || current.PasswordHash != user.PasswordHash {
		for _, key := range attemptKeys {
			m.finishLoginAttemptLocked(key, true)
		}
		return LoginChallenge{}, ErrInvalidCredentials
	}
	m.finishLoginAttemptLocked(attemptKey, false)
	m.finishLoginAttemptLocked(ipKey, false)
	delete(m.loginAttempts, attemptKey)
	token, err := randomToken(32)
	if err != nil {
		return LoginChallenge{}, err
	}
	challenge := pendingChallenge{Token: token, UserID: user.ID, ExpiresAt: now.Add(challengeLifetime)}
	response := LoginChallenge{Challenge: token, Next: "totp", UserID: current.ID}
	if current.EncryptedTOTPSecret == "" {
		secret, enrollment, err := newEnrollment(current.Username)
		if err != nil {
			return LoginChallenge{}, err
		}
		challenge.SetupSecret = secret
		challenge.Enrollment = &enrollment
		response.Next = "setup"
		response.Enrollment = &enrollment
	}
	m.challenges[token] = challenge
	return response, nil
}

// CompleteTOTP validates an enrolled authenticator code and creates a session.
func (m *Manager) CompleteTOTP(ctx context.Context, challengeToken, code string) (Session, error) {
	return m.completeAuthenticator(ctx, challengeToken, code)
}

// CompleteSetup verifies first-login enrollment, persists it, and returns recovery codes once.
func (m *Manager) CompleteSetup(ctx context.Context, challengeToken, code string) (Session, []string, error) {
	now := m.now()
	m.mu.Lock()
	challenge, user, err := m.challengeUserLocked(challengeToken, now)
	if err != nil {
		m.mu.Unlock()
		return Session{}, nil, err
	}
	if challenge.SetupSecret == "" || user.EncryptedTOTPSecret != "" {
		m.mu.Unlock()
		return Session{}, nil, ErrInvalidChallenge
	}
	if err := m.reserveSecondFactorLocked(challengeToken, user.ID, now); err != nil {
		m.mu.Unlock()
		return Session{}, nil, err
	}
	secret := challenge.SetupSecret
	m.mu.Unlock()
	step, valid, err := verifyTOTP(secret, code, now, 0)
	if err != nil {
		return Session{}, nil, err
	}
	if !valid {
		return Session{}, nil, ErrInvalidCode
	}
	codes, hashes, err := newRecoveryCodes()
	if err != nil {
		return Session{}, nil, err
	}
	encryptedSecret, err := sealSecret(m.encryptionKey, secret, user.ID)
	if err != nil {
		return Session{}, nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	challenge, user, err = m.reservedChallengeUserLocked(challengeToken, now)
	if err != nil || challenge.SetupSecret != secret || user.EncryptedTOTPSecret != "" {
		return Session{}, nil, ErrInvalidChallenge
	}
	next := clonePersistentState(m.state)
	index := slices.IndexFunc(next.Users, func(candidate persistedUser) bool { return candidate.ID == user.ID })
	next.Users[index].EncryptedTOTPSecret = encryptedSecret
	next.Users[index].RecoveryCodeHashes = hashes
	next.Users[index].LastTOTPStep = step
	next.Users[index].UpdatedAt = now
	if err := m.commitLocked(ctx, next); err != nil {
		return Session{}, nil, err
	}
	delete(m.challenges, challengeToken)
	delete(m.secondFactor, user.ID)
	session, err := m.newSessionLocked(next.Users[index], now)
	return session, codes, err
}

// CompleteRecovery consumes one recovery code and creates a session.
func (m *Manager) CompleteRecovery(ctx context.Context, challengeToken, code string) (Session, error) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	challenge, user, err := m.challengeUserLocked(challengeToken, now)
	if err != nil || challenge.SetupSecret != "" || user.EncryptedTOTPSecret == "" {
		return Session{}, ErrInvalidChallenge
	}
	if err := m.reserveSecondFactorLocked(challengeToken, user.ID, now); err != nil {
		return Session{}, err
	}
	index := recoveryCodeIndex(user.RecoveryCodeHashes, code)
	if index < 0 {
		return Session{}, ErrInvalidCode
	}
	next := clonePersistentState(m.state)
	userIndex := slices.IndexFunc(next.Users, func(candidate persistedUser) bool { return candidate.ID == user.ID })
	next.Users[userIndex].RecoveryCodeHashes = slices.Delete(next.Users[userIndex].RecoveryCodeHashes, index, index+1)
	next.Users[userIndex].UpdatedAt = now
	if err := m.commitLocked(ctx, next); err != nil {
		return Session{}, err
	}
	delete(m.challenges, challengeToken)
	delete(m.secondFactor, user.ID)
	return m.newSessionLocked(next.Users[userIndex], now)
}

func (m *Manager) completeAuthenticator(ctx context.Context, challengeToken, code string) (Session, error) {
	now := m.now()
	m.mu.Lock()
	challenge, user, err := m.challengeUserLocked(challengeToken, now)
	if err != nil {
		m.mu.Unlock()
		return Session{}, err
	}
	if challenge.SetupSecret != "" || user.EncryptedTOTPSecret == "" {
		m.mu.Unlock()
		return Session{}, ErrInvalidChallenge
	}
	// The attempt is counted before the lock is released, so concurrent
	// requests on one challenge cannot exceed the challenge or account limits.
	if err := m.reserveSecondFactorLocked(challengeToken, user.ID, now); err != nil {
		m.mu.Unlock()
		return Session{}, err
	}
	secret, err := openSecret(m.encryptionKey, user.EncryptedTOTPSecret, user.ID)
	lastStep := user.LastTOTPStep
	m.mu.Unlock()
	if err != nil {
		return Session{}, fmt.Errorf("opening totp secret: %w", err)
	}
	step, valid, err := verifyTOTP(secret, code, now, lastStep)
	if err != nil {
		return Session{}, err
	}
	if !valid {
		return Session{}, ErrInvalidCode
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	challenge, user, err = m.reservedChallengeUserLocked(challengeToken, now)
	if err != nil || challenge.SetupSecret != "" || user.LastTOTPStep >= step {
		return Session{}, ErrInvalidChallenge
	}
	next := clonePersistentState(m.state)
	index := slices.IndexFunc(next.Users, func(candidate persistedUser) bool { return candidate.ID == user.ID })
	next.Users[index].LastTOTPStep = step
	next.Users[index].UpdatedAt = now
	if err := m.commitLocked(ctx, next); err != nil {
		return Session{}, err
	}
	delete(m.challenges, challengeToken)
	delete(m.secondFactor, user.ID)
	return m.newSessionLocked(next.Users[index], now)
}

// NewGuestSession creates a session for the persistent Guest workspace. The
// number of live Guest sessions and their creation rate per client are bounded.
func (m *Manager) NewGuestSession(remote string) (Session, error) {
	if !m.guestEnabled {
		return Session{}, ErrForbidden
	}
	now := m.now()
	host := remoteHost(remote)
	attemptKey := "guest|" + host
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.guestOrganization == "" {
		return Session{}, ErrForbidden
	}
	m.pruneLocked(now)
	if m.activeLoginAttemptLocked(attemptKey, now).Failures >= m.maxGuestPerHost {
		return Session{}, ErrRateLimited
	}
	// Every attempt, admitted or not, consumes the per-client budget.
	m.reserveLoginAttemptLocked(attemptKey, now)
	m.finishLoginAttemptLocked(attemptKey, true)
	liveCapReached := func() bool {
		return m.guestSessions >= m.maxGuestSessions ||
			m.guestSessionsByHost[host] >= m.maxGuestPerHost*guestLiveSessionsPerHostFactor
	}
	if liveCapReached() && now.Sub(m.lastPrune) >= guestCapPruneInterval {
		// Expired sessions linger until the next sweep; at a cap, sweep early
		// (at most once per guestCapPruneInterval) so they stop occupying slots.
		m.lastPrune = time.Time{}
		m.pruneLocked(now)
	}
	if liveCapReached() {
		return Session{}, ErrRateLimited
	}
	token, err := randomToken(32)
	if err != nil {
		return Session{}, err
	}
	csrfToken, err := randomToken(24)
	if err != nil {
		return Session{}, err
	}
	session := Session{
		Token: token, CSRFToken: csrfToken, ExpiresAt: now.Add(sessionLifetime), guestHost: host,
		Principal: Principal{
			UserID: RoleGuest, Username: "Guest", Role: RoleGuest,
			OrganizationIDs: []string{m.guestOrganization},
		},
	}
	m.storeSessionLocked(token, session)
	session.Principal = clonePrincipal(session.Principal)
	return session, nil
}

// Session resolves an opaque cookie token and refreshes no state.
func (m *Manager) Session(token string) (Session, bool) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	session, exists := m.sessions[token]
	if !exists || !session.ExpiresAt.After(now) {
		m.deleteSessionLocked(token)
		return Session{}, false
	}
	session.Principal = clonePrincipal(session.Principal)
	return session, true
}

// Logout invalidates a session token.
func (m *Manager) Logout(token string) {
	m.mu.Lock()
	m.deleteSessionLocked(token)
	m.mu.Unlock()
}

func (m *Manager) revokeUserSessionsLocked(userID string) {
	for token, session := range m.sessions {
		if session.Principal.UserID == userID {
			m.deleteSessionLocked(token)
		}
	}
}

// Users returns secret-free account records.
func (m *Manager) Users() []UserView {
	m.mu.Lock()
	defer m.mu.Unlock()
	views := make([]UserView, 0, len(m.state.Users))
	for _, user := range m.state.Users {
		views = append(views, userView(user))
	}
	slices.SortFunc(views, func(left, right UserView) int { return strings.Compare(left.Username, right.Username) })
	return views
}

// CreateUser creates a local account that must enroll TOTP.
func (m *Manager) CreateUser(
	ctx context.Context,
	username string,
	password string,
	access Access,
) (UserView, error) {
	username = strings.TrimSpace(username)
	if err := validateUsername(username); err != nil {
		return UserView{}, err
	}
	passwordHash, err := hashPassword(password)
	if err != nil {
		return UserView{}, err
	}
	id, err := randomToken(16)
	if err != nil {
		return UserView{}, err
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	access, err = m.normalizeAccessLocked(access, false)
	if err != nil {
		return UserView{}, err
	}
	usernameKey := normalizeUsername(username)
	if _, exists := m.userByUsernameKeyLocked(usernameKey); exists {
		return UserView{}, ErrConflict
	}
	user := persistedUser{
		ID: id, Username: username, UsernameKey: usernameKey, Role: access.Role,
		AllOrganizations: access.AllOrganizations, OrganizationIDs: access.OrganizationIDs,
		PasswordHash: passwordHash, AuthSource: AuthSourceLocal,
		CreatedAt: now, UpdatedAt: now,
	}
	next := clonePersistentState(m.state)
	next.Users = append(next.Users, user)
	if err := m.commitLocked(ctx, next); err != nil {
		return UserView{}, err
	}
	return userView(user), nil
}

// CreateEntraUser creates a passwordless account that must link a pre-approved
// Microsoft Entra login before it can open a session.
func (m *Manager) CreateEntraUser(
	ctx context.Context,
	username string,
	externalLogin string,
	access Access,
) (UserView, error) {
	username = strings.TrimSpace(username)
	if err := validateUsername(username); err != nil {
		return UserView{}, err
	}
	externalLogin = strings.TrimSpace(externalLogin)
	if err := validateExternalLogin(externalLogin); err != nil {
		return UserView{}, err
	}
	id, err := randomToken(16)
	if err != nil {
		return UserView{}, err
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	access, err = m.normalizeAccessLocked(access, false)
	if err != nil {
		return UserView{}, err
	}
	usernameKey := normalizeUsername(username)
	if _, exists := m.userByUsernameKeyLocked(usernameKey); exists || m.externalLoginExistsLocked(externalLogin, "") {
		return UserView{}, ErrConflict
	}
	user := persistedUser{
		ID: id, Username: username, UsernameKey: usernameKey, Role: access.Role,
		AllOrganizations: access.AllOrganizations, OrganizationIDs: access.OrganizationIDs,
		AuthSource: AuthSourceEntra, ExternalLogin: externalLogin,
		CreatedAt: now, UpdatedAt: now,
	}
	next := clonePersistentState(m.state)
	next.Users = append(next.Users, user)
	if err := m.commitLocked(ctx, next); err != nil {
		return UserView{}, err
	}
	return userView(user), nil
}

// CompleteEntraLogin binds or resolves a verified Entra identity and creates
// the same server-side session used by local authentication.
func (m *Manager) CompleteEntraLogin(ctx context.Context, identity ExternalIdentity) (Session, error) {
	identity.TenantID = strings.TrimSpace(identity.TenantID)
	identity.ObjectID = strings.TrimSpace(identity.ObjectID)
	identity.PreferredUsername = strings.TrimSpace(identity.PreferredUsername)
	if identity.TenantID == "" || identity.ObjectID == "" || validateExternalLogin(identity.PreferredUsername) != nil {
		return Session{}, ErrInvalidExternalIdentity
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	index := slices.IndexFunc(m.state.Users, func(user persistedUser) bool {
		return user.AuthSource == AuthSourceEntra &&
			strings.EqualFold(user.ExternalTenantID, identity.TenantID) &&
			strings.EqualFold(user.ExternalObjectID, identity.ObjectID)
	})
	if index < 0 {
		index = slices.IndexFunc(m.state.Users, func(user persistedUser) bool {
			return user.AuthSource == AuthSourceEntra && user.ExternalObjectID == "" &&
				normalizeUsername(user.ExternalLogin) == normalizeUsername(identity.PreferredUsername)
		})
		if index < 0 {
			return Session{}, ErrInvalidCredentials
		}
		if m.state.Users[index].Disabled {
			return Session{}, ErrInvalidCredentials
		}
		next := clonePersistentState(m.state)
		next.Users[index].ExternalTenantID = identity.TenantID
		next.Users[index].ExternalObjectID = identity.ObjectID
		next.Users[index].ExternalLinkedAt = now
		next.Users[index].UpdatedAt = now
		if err := m.commitLocked(ctx, next); err != nil {
			return Session{}, err
		}
	}
	user := m.state.Users[index]
	if user.Disabled || user.AuthSource != AuthSourceEntra {
		return Session{}, ErrInvalidCredentials
	}
	return m.newSessionLocked(user, now)
}

// UpdateUser changes role, organization access, and disabled state. Any
// effective authorization change revokes the account's active sessions.
func (m *Manager) UpdateUser(ctx context.Context, id string, update UserUpdate) (UserView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := clonePersistentState(m.state)
	index := slices.IndexFunc(next.Users, func(user persistedUser) bool { return user.ID == id })
	if index < 0 {
		return UserView{}, ErrNotFound
	}
	if next.Users[index].IsBootstrapAdministrator {
		return UserView{}, ErrForbidden
	}
	if update.ResetExternalIdentity && next.Users[index].AuthSource != AuthSourceEntra {
		return UserView{}, ErrForbidden
	}
	current := next.Users[index]
	requestedRole := strings.TrimSpace(update.Role)
	allowEmpty := current.Role == RoleUser && !current.AllOrganizations && len(current.OrganizationIDs) == 0 &&
		(requestedRole == "" || requestedRole == RoleUser) && !update.AllOrganizations &&
		len(update.OrganizationIDs) == 0 && (current.Disabled != update.Disabled || update.ResetExternalIdentity)
	access, err := m.normalizeAccessLocked(update.Access, allowEmpty)
	if err != nil {
		return UserView{}, err
	}
	user := &next.Users[index]
	changed := user.Role != access.Role || user.AllOrganizations != access.AllOrganizations ||
		!slices.Equal(user.OrganizationIDs, access.OrganizationIDs) || user.Disabled != update.Disabled
	resetIdentity := update.ResetExternalIdentity && user.ExternalObjectID != ""
	changed = changed || resetIdentity
	if !changed {
		return userView(*user), nil
	}
	user.Role = access.Role
	user.AllOrganizations = access.AllOrganizations
	user.OrganizationIDs = access.OrganizationIDs
	user.Disabled = update.Disabled
	if update.Disabled || resetIdentity {
		user.APITokens = nil // locking an account out must not leave its tokens for a later re-enable
	}
	if update.ResetExternalIdentity {
		user.ExternalTenantID = ""
		user.ExternalObjectID = ""
		user.ExternalLinkedAt = time.Time{}
	}
	next.Users[index].UpdatedAt = m.now()
	if err := m.commitLocked(ctx, next); err != nil {
		return UserView{}, err
	}
	m.revokeUserSessionsLocked(id)
	return userView(next.Users[index]), nil
}

// DeleteUser erases an account with its credentials, recovery codes, external
// identity and API tokens, and ends its sessions. The bootstrap administrator
// is recreated from configuration and cannot be deleted.
func (m *Manager) DeleteUser(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := clonePersistentState(m.state)
	index := slices.IndexFunc(next.Users, func(user persistedUser) bool { return user.ID == id })
	if index < 0 {
		return ErrNotFound
	}
	if next.Users[index].IsBootstrapAdministrator {
		return ErrForbidden
	}
	next.Users = slices.Delete(next.Users, index, index+1)
	if err := m.commitLocked(ctx, next); err != nil {
		return err
	}
	m.revokeUserSessionsLocked(id)
	delete(m.secondFactor, id)
	return nil
}

// RegisterOrganization updates the in-memory catalog after organization
// creation or rename.
func (m *Manager) RegisterOrganization(ref OrganizationRef) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	nextCatalog := m.organizations.clone()
	if err := nextCatalog.register(ref); err != nil {
		return err
	}
	m.organizations = nextCatalog
	return nil
}

// RemoveOrganizationAssignments removes a deleted organization from every
// account without widening access and revokes affected sessions. A scoped user
// may intentionally retain zero grants until an administrator reassigns it.
func (m *Manager) RemoveOrganizationAssignments(ctx context.Context, organizationID string) error {
	organizationID = strings.TrimSpace(organizationID)
	if organizationID == "" {
		return errors.New("auth: organization id is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := clonePersistentState(m.state)
	affected := make(map[string]struct{})
	changed := false
	for index := range next.Users {
		user := &next.Users[index]
		grantIndex := slices.Index(user.OrganizationIDs, organizationID)
		if grantIndex < 0 {
			continue
		}
		user.OrganizationIDs = slices.Delete(user.OrganizationIDs, grantIndex, grantIndex+1)
		user.UpdatedAt = m.now()
		affected[user.ID] = struct{}{}
		changed = true
	}
	if next.GuestOrganizationID == organizationID {
		next.GuestOrganizationID = ""
		changed = true
	}
	if changed {
		if err := m.commitLocked(ctx, next); err != nil {
			return err
		}
	}
	m.organizations.remove(organizationID)
	if m.guestOrganization == organizationID {
		m.guestOrganization = ""
	}
	for id := range affected {
		m.revokeUserSessionsLocked(id)
	}
	return nil
}

// CanAccessTopology checks administrator, global, Guest workspace, or stable
// organization-ID membership.
func (m *Manager) CanAccessTopology(principal Principal, _ string, organizationID string) bool {
	if principal.IsGuest() {
		organizationID = strings.TrimSpace(organizationID)
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.guestEnabled && organizationID != "" && organizationID == m.guestOrganization
	}
	organizationID = strings.TrimSpace(organizationID)
	if organizationID == "" {
		return false
	}
	m.mu.Lock()
	registered := m.organizations.contains(organizationID)
	m.mu.Unlock()
	if !registered {
		return false
	}
	return principal.IsAdmin() || principal.AllOrganizations || slices.Contains(principal.OrganizationIDs, organizationID)
}

// CanCreateInOrganization checks the stable organization requested for a new topology.
func (m *Manager) CanCreateInOrganization(principal Principal, organizationID string) bool {
	organizationID = strings.TrimSpace(organizationID)
	if organizationID == "" {
		return false
	}
	m.mu.Lock()
	registered := m.organizations.contains(organizationID)
	guestOrganization := m.guestOrganization
	m.mu.Unlock()
	if !registered {
		return false
	}
	if principal.IsGuest() {
		return m.guestEnabled && organizationID == guestOrganization
	}
	return principal.IsAdmin() || principal.AllOrganizations || slices.Contains(principal.OrganizationIDs, organizationID)
}

func (m *Manager) challengeUserLocked(token string, now time.Time) (pendingChallenge, persistedUser, error) {
	if challenge, exists := m.challenges[token]; exists && challenge.FailedChecks >= maxChallengeTries {
		delete(m.challenges, token)
		return pendingChallenge{}, persistedUser{}, ErrInvalidChallenge
	}
	return m.reservedChallengeUserLocked(token, now)
}

// reservedChallengeUserLocked revalidates a challenge whose current attempt
// was already counted by reserveSecondFactorLocked.
func (m *Manager) reservedChallengeUserLocked(token string, now time.Time) (pendingChallenge, persistedUser, error) {
	challenge, exists := m.challenges[token]
	if !exists || !challenge.ExpiresAt.After(now) {
		delete(m.challenges, token)
		return pendingChallenge{}, persistedUser{}, ErrInvalidChallenge
	}
	user, exists := m.userByIDLocked(challenge.UserID)
	if !exists || user.Disabled {
		delete(m.challenges, token)
		return pendingChallenge{}, persistedUser{}, ErrInvalidChallenge
	}
	return challenge, user, nil
}

// reserveSecondFactorLocked counts a verification attempt as failed before the
// code is checked. A successful verification consumes the challenge and clears
// the account's failure record; a failed one leaves both counters in place.
func (m *Manager) reserveSecondFactorLocked(token, userID string, now time.Time) error {
	state := m.secondFactor[userID]
	if now.Before(state.LockedUntil) {
		return ErrRateLimited
	}
	if !state.LastFailure.IsZero() && now.Sub(state.LastFailure) >= secondFactorFailureTTL {
		state = secondFactorState{}
	}
	state.Failures++
	state.LastFailure = now
	if state.Failures%maxChallengeTries == 0 {
		lockout := secondFactorLockout << min(state.Failures/maxChallengeTries-1, 6)
		state.LockedUntil = now.Add(min(lockout, maxSecondFactorLockout))
	}
	m.secondFactor[userID] = state
	if challenge, exists := m.challenges[token]; exists {
		challenge.FailedChecks++
		m.challenges[token] = challenge
	}
	return nil
}

func (m *Manager) newSessionLocked(user persistedUser, now time.Time) (Session, error) {
	return m.newPrincipalSessionLocked(Principal{
		UserID: user.ID, Username: user.Username, Role: user.Role,
		AllOrganizations: user.Role == RoleAdmin || user.AllOrganizations,
		OrganizationIDs:  slices.Clone(user.OrganizationIDs),
	}, now)
}

func (m *Manager) newPrincipalSessionLocked(principal Principal, now time.Time) (Session, error) {
	token, err := randomToken(32)
	if err != nil {
		return Session{}, err
	}
	csrfToken, err := randomToken(24)
	if err != nil {
		return Session{}, err
	}
	session := Session{Token: token, CSRFToken: csrfToken, Principal: clonePrincipal(principal), ExpiresAt: now.Add(sessionLifetime)}
	m.storeSessionLocked(token, session)
	session.Principal = clonePrincipal(session.Principal)
	return session, nil
}

func (m *Manager) storeSessionLocked(token string, session Session) {
	if previous, exists := m.sessions[token]; exists {
		m.countGuestLocked(previous, -1)
	}
	m.sessions[token] = session
	m.countGuestLocked(session, 1)
}

func (m *Manager) deleteSessionLocked(token string) {
	if session, exists := m.sessions[token]; exists {
		m.countGuestLocked(session, -1)
		delete(m.sessions, token)
	}
}

func (m *Manager) countGuestLocked(session Session, delta int) {
	if !session.Principal.IsGuest() {
		return
	}
	m.guestSessions += delta
	if session.guestHost == "" {
		return
	}
	if m.guestSessionsByHost == nil {
		m.guestSessionsByHost = make(map[string]int)
	}
	if m.guestSessionsByHost[session.guestHost] += delta; m.guestSessionsByHost[session.guestHost] <= 0 {
		delete(m.guestSessionsByHost, session.guestHost)
	}
}

func (m *Manager) userByUsernameKeyLocked(usernameKey string) (persistedUser, bool) {
	index := slices.IndexFunc(m.state.Users, func(user persistedUser) bool { return user.UsernameKey == usernameKey })
	if index < 0 {
		return persistedUser{}, false
	}
	user := m.state.Users[index]
	user.OrganizationIDs = slices.Clone(user.OrganizationIDs)
	user.RecoveryCodeHashes = slices.Clone(user.RecoveryCodeHashes)
	return user, true
}

func (m *Manager) userByIDLocked(id string) (persistedUser, bool) {
	index := slices.IndexFunc(m.state.Users, func(user persistedUser) bool { return user.ID == id })
	if index < 0 {
		return persistedUser{}, false
	}
	user := m.state.Users[index]
	user.OrganizationIDs = slices.Clone(user.OrganizationIDs)
	user.RecoveryCodeHashes = slices.Clone(user.RecoveryCodeHashes)
	return user, true
}

func (m *Manager) activeLoginAttemptLocked(key string, now time.Time) loginAttempt {
	attempt := m.loginAttempts[key]
	if attempt.StartedAt.IsZero() || now.Sub(attempt.StartedAt) >= loginAttemptWindow {
		return loginAttempt{}
	}
	return attempt
}

func (m *Manager) reserveLoginAttemptLocked(key string, now time.Time) {
	attempt := m.activeLoginAttemptLocked(key, now)
	if attempt.StartedAt.IsZero() {
		attempt = loginAttempt{StartedAt: now}
	}
	attempt.InFlight++
	m.loginAttempts[key] = attempt
}

func (m *Manager) finishLoginAttemptLocked(key string, failed bool) {
	attempt, exists := m.loginAttempts[key]
	if !exists {
		return
	}
	if attempt.InFlight > 0 {
		attempt.InFlight--
	}
	if failed {
		attempt.Failures++
	}
	if attempt.Failures == 0 && attempt.InFlight == 0 {
		delete(m.loginAttempts, key)
		return
	}
	m.loginAttempts[key] = attempt
}

func (m *Manager) pruneLocked(now time.Time) {
	if elapsed := now.Sub(m.lastPrune); elapsed >= 0 && elapsed < pruneInterval {
		return
	}
	m.lastPrune = now
	for token, session := range m.sessions {
		if !session.ExpiresAt.After(now) {
			m.deleteSessionLocked(token)
		}
	}
	for token, challenge := range m.challenges {
		if !challenge.ExpiresAt.After(now) {
			delete(m.challenges, token)
		}
	}
	for key, attempt := range m.loginAttempts {
		if now.Sub(attempt.StartedAt) >= loginAttemptWindow {
			delete(m.loginAttempts, key)
		}
	}
	for userID, state := range m.secondFactor {
		if !now.Before(state.LockedUntil) && now.Sub(state.LastFailure) >= secondFactorFailureTTL {
			delete(m.secondFactor, userID)
		}
	}
}

func (m *Manager) commitLocked(ctx context.Context, next persistentState) error {
	if err := m.saveState(ctx, next); err != nil {
		return err
	}
	m.state = next
	return nil
}

func userView(user persistedUser) UserView {
	return UserView{
		ID: user.ID, Username: user.Username, Role: user.Role,
		AllOrganizations: user.Role == RoleAdmin || user.AllOrganizations,
		OrganizationIDs:  slices.Clone(user.OrganizationIDs), TOTPConfigured: user.EncryptedTOTPSecret != "",
		AuthSource: user.AuthSource, ExternalLogin: user.ExternalLogin, ExternalLinked: user.ExternalObjectID != "",
		Disabled: user.Disabled, Protected: user.IsBootstrapAdministrator,
		CreatedAt: user.CreatedAt, UpdatedAt: user.UpdatedAt,
	}
}

func normalizeUsername(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

func positiveOr(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}

// remoteHost returns the throttling key for a client address. IPv6 clients
// usually control a whole /64, so their addresses are aggregated to that
// prefix; otherwise one client could rotate through fresh per-address budgets.
func remoteHost(value string) string {
	value = strings.TrimSpace(value)
	host, _, err := net.SplitHostPort(value)
	if err != nil {
		host = value
	}
	host = strings.ToLower(host)
	address, parseErr := netip.ParseAddr(host)
	if parseErr != nil {
		return host
	}
	address = address.Unmap()
	if address.Is6() {
		prefix, prefixErr := address.Prefix(64)
		if prefixErr == nil {
			return prefix.String()
		}
	}
	return address.String()
}

func validateUsername(value string) error {
	value = strings.TrimSpace(value)
	if len(value) < 3 || len(value) > 80 {
		return errors.New("auth: username must contain between 3 and 80 characters")
	}
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return errors.New("auth: username contains control characters")
		}
	}
	return nil
}

func validateExternalLogin(value string) error {
	value = strings.TrimSpace(value)
	if len(value) < 3 || len(value) > 254 || !strings.Contains(value, "@") {
		return errors.New("auth: Microsoft account login must be a valid user principal name")
	}
	for _, character := range value {
		if character <= 0x20 || character == 0x7f {
			return errors.New("auth: Microsoft account login contains invalid characters")
		}
	}
	return nil
}

func (m *Manager) externalLoginExistsLocked(externalLogin, exceptID string) bool {
	key := normalizeUsername(externalLogin)
	return slices.ContainsFunc(m.state.Users, func(user persistedUser) bool {
		return user.ID != exceptID && user.AuthSource == AuthSourceEntra && normalizeUsername(user.ExternalLogin) == key
	})
}

func (m *Manager) normalizeAccessLocked(access Access, allowEmpty bool) (Access, error) {
	access.Role = strings.TrimSpace(access.Role)
	if access.Role == "" {
		access.Role = RoleUser
	}
	if access.Role != RoleAdmin && access.Role != RoleUser {
		return Access{}, errors.New("auth: account role is invalid")
	}
	organizationIDs := normalizeIDs(access.OrganizationIDs)
	if len(organizationIDs) > 64 {
		return Access{}, errors.New("auth: too many organization assignments")
	}
	for _, id := range organizationIDs {
		if !m.organizations.contains(id) {
			return Access{}, errors.New("auth: organization assignment is not registered")
		}
	}
	if access.Role == RoleAdmin {
		if len(organizationIDs) != 0 {
			return Access{}, errors.New("auth: administrator cannot have scoped organization assignments")
		}
		return Access{Role: RoleAdmin, AllOrganizations: true, OrganizationIDs: []string{}}, nil
	}
	if access.AllOrganizations && len(organizationIDs) != 0 {
		return Access{}, errors.New("auth: global access cannot include scoped organization assignments")
	}
	if !access.AllOrganizations && len(organizationIDs) == 0 && !allowEmpty {
		return Access{}, errors.New("auth: at least one organization is required")
	}
	return Access{
		Role:             RoleUser,
		AllOrganizations: access.AllOrganizations,
		OrganizationIDs:  organizationIDs,
	}, nil
}

func normalizeIDs(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	slices.Sort(result)
	return result
}

func validatePersistentState(
	state persistentState,
	encryptionKey []byte,
	organizations organizationCatalog,
) error {
	if state.Version != authStateVersion {
		return fmt.Errorf("auth: unsupported state version %d", state.Version)
	}
	if state.GuestOrganizationID != "" && !organizations.contains(state.GuestOrganizationID) {
		return errors.New("auth: guest organization assignment is not registered")
	}
	userIDs := make(map[string]struct{}, len(state.Users))
	usernames := make(map[string]struct{}, len(state.Users))
	externalLogins := make(map[string]struct{}, len(state.Users))
	externalObjects := make(map[string]struct{}, len(state.Users))
	for _, user := range state.Users {
		if user.ID == "" || user.UsernameKey == "" || normalizeUsername(user.Username) != user.UsernameKey {
			return errors.New("auth: account state contains an invalid identity")
		}
		if _, exists := userIDs[user.ID]; exists {
			return errors.New("auth: account state contains duplicate ids")
		}
		if _, exists := usernames[user.UsernameKey]; exists {
			return errors.New("auth: account state contains duplicate usernames")
		}
		userIDs[user.ID] = struct{}{}
		usernames[user.UsernameKey] = struct{}{}
		if user.Role != RoleAdmin && user.Role != RoleUser {
			return errors.New("auth: account state contains an invalid role")
		}
		if len(user.LegacyOrganizations) != 0 {
			return errors.New("auth: account state contains legacy organization names")
		}
		if len(user.OrganizationIDs) > 64 || !slices.Equal(user.OrganizationIDs, normalizeIDs(user.OrganizationIDs)) {
			return errors.New("auth: account state contains invalid organization assignments")
		}
		for _, organizationID := range user.OrganizationIDs {
			if !organizations.contains(organizationID) {
				return errors.New("auth: account state contains an unregistered organization assignment")
			}
		}
		if user.Role == RoleAdmin {
			if !user.AllOrganizations || len(user.OrganizationIDs) != 0 {
				return errors.New("auth: administrator account contains scoped organization access")
			}
		} else if user.AllOrganizations && len(user.OrganizationIDs) != 0 {
			return errors.New("auth: global account contains scoped organization access")
		}
		if user.IsBootstrapAdministrator {
			validBootstrap := user.ID == bootstrapAdminID && user.Role == RoleAdmin &&
				user.AllOrganizations && !user.Disabled && user.AuthSource == AuthSourceLocal
			if !validBootstrap {
				return errors.New("auth: bootstrap administrator protections are invalid")
			}
		}
		switch user.AuthSource {
		case AuthSourceLocal:
			if user.ExternalLogin != "" || user.ExternalTenantID != "" || user.ExternalObjectID != "" || !user.ExternalLinkedAt.IsZero() {
				return errors.New("auth: local account contains an external identity")
			}
			if _, _, _, err := parsePasswordHash(user.PasswordHash); err != nil {
				return err
			}
		case AuthSourceEntra:
			if user.PasswordHash != "" || user.EncryptedTOTPSecret != "" ||
				len(user.RecoveryCodeHashes) != 0 || user.LastTOTPStep != 0 || user.IsBootstrapAdministrator {
				return errors.New("auth: Entra account contains local authentication secrets")
			}
			if err := validateExternalLogin(user.ExternalLogin); err != nil {
				return err
			}
			loginKey := normalizeUsername(user.ExternalLogin)
			if _, exists := externalLogins[loginKey]; exists {
				return errors.New("auth: account state contains duplicate external logins")
			}
			externalLogins[loginKey] = struct{}{}
			if (user.ExternalTenantID == "") != (user.ExternalObjectID == "") {
				return errors.New("auth: account state contains an incomplete external identity")
			}
			if (user.ExternalObjectID == "") != user.ExternalLinkedAt.IsZero() {
				return errors.New("auth: account state contains an inconsistent external link timestamp")
			}
			if user.ExternalObjectID != "" {
				objectKey := strings.ToLower(user.ExternalTenantID + "|" + user.ExternalObjectID)
				if _, exists := externalObjects[objectKey]; exists {
					return errors.New("auth: account state contains duplicate external identities")
				}
				externalObjects[objectKey] = struct{}{}
			}
		default:
			return errors.New("auth: account state contains an invalid authentication source")
		}
		if user.EncryptedTOTPSecret != "" {
			secret, err := openSecret(encryptionKey, user.EncryptedTOTPSecret, user.ID)
			if err != nil {
				return err
			}
			if _, err := validateTOTPSecret(secret); err != nil {
				return err
			}
		}
	}
	return nil
}

func randomToken(size int) (string, error) {
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("generating authentication token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}
