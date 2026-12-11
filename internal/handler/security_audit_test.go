package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"wiredraft/internal/auth"
	"wiredraft/internal/model"
)

// sendWithCSRF performs a cookie-authenticated mutation the way the browser does.
func sendWithCSRF(t *testing.T, handler http.Handler, method, path string, body any, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	request := newJSONRequest(t, method, path, body, cookie)
	request.Header.Set("Origin", "http://example.com")
	request.Header.Set("X-CSRF-Token", csrf)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestStrictTransportSecurityFollowsSecureCookies(t *testing.T) {
	t.Parallel()
	for _, secure := range []bool{true, false} {
		handler, _, _ := newAuthenticatedTestHandler(t, auth.Config{
			AdminUsername: "admin", AdminPassword: authTestPassword, CookieSecure: secure,
		})
		response := performJSONRequest(t, handler, http.MethodGet, "/api/v1/health", nil, nil)
		if got := response.Header().Get("Strict-Transport-Security") != ""; got != secure {
			t.Fatalf("HSTS present = %v with secure cookies = %v", got, secure)
		}
		if response.Header().Get("Permissions-Policy") == "" || response.Header().Get("Cross-Origin-Opener-Policy") != "same-origin" {
			t.Fatalf("isolation headers missing: %v", response.Header())
		}
	}
}

func TestGuestWorkspaceSharesWorkWhileGuestAccessIsOn(t *testing.T) {
	t.Parallel()
	handler, authManager, _ := newAuthenticatedTestHandler(t, auth.Config{
		AdminUsername: "admin", AdminPassword: authTestPassword, GuestEnabled: true,
	})
	guestResponse := performJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/guest", map[string]any{}, nil)
	cookie := guestResponse.Result().Cookies()[0]
	var login struct {
		Session auth.SessionView `json:"session"`
	}
	decodeResponse(t, guestResponse, &login)
	createResponse := sendWithCSRF(t, handler, http.MethodPost, "/api/v1/topologies", map[string]string{
		"name": "Guest map", "template": "blank",
	}, cookie, login.Session.CSRFToken)
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("guest create status = %d; body = %s", createResponse.Code, createResponse.Body.String())
	}
	var created model.Topology
	decodeResponse(t, createResponse, &created)
	shareResponse := sendWithCSRF(t, handler, http.MethodPost, "/api/v1/topologies/"+created.ID+"/shares",
		createShareGrantRequest{Name: "Public"}, cookie, login.Session.CSRFToken)
	if shareResponse.Code != http.StatusCreated {
		t.Fatalf("guest share status = %d; body = %s", shareResponse.Code, shareResponse.Body.String())
	}
	var share shareGrantResponse
	decodeResponse(t, shareResponse, &share)
	if response := performJSONRequest(t, handler, http.MethodGet, share.Path, nil, nil); response.Code != http.StatusOK {
		t.Fatalf("shared read status = %d, want 200", response.Code)
	}
	if !authManager.ShareLinksServed(created.OrganizationID) {
		t.Fatal("Guest workspace links must be served while Guest access is on")
	}
}

func TestAdministratorDeletesAccount(t *testing.T) {
	t.Parallel()
	const secret = "JBSWY3DPEHPK3PXP"                           // #nosec G101 -- public RFC-compatible test fixture.
	const leaverPassword = "another sufficiently long password" // #nosec G101 -- test-only credential.
	handler, authManager, topologyStore := newAuthenticatedTestHandler(t, auth.Config{
		AdminUsername: "admin", AdminPassword: authTestPassword, AdminTOTPSecret: secret, GuestEnabled: true,
	})
	var challenge auth.LoginChallenge
	decodeResponse(t, performJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin", "password": authTestPassword,
	}, nil), &challenge)
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	verifyResponse := performJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/totp", map[string]string{
		"challenge": challenge.Challenge, "code": code,
	}, nil)
	if verifyResponse.Code != http.StatusOK {
		t.Fatalf("totp status = %d; body = %s", verifyResponse.Code, verifyResponse.Body.String())
	}
	cookie := verifyResponse.Result().Cookies()[0]
	var verified struct {
		Session auth.SessionView `json:"session"`
	}
	decodeResponse(t, verifyResponse, &verified)
	csrf := verified.Session.CSRFToken

	organization := testOrganization(t, topologyStore, auth.GuestOrganizationName)
	account := map[string]any{ // #nosec G101 -- test-only request credential.
		"username": "leaver", "password": leaverPassword,
		"role": auth.RoleUser, "organizationIds": []string{organization.ID},
	}
	createdResponse := sendWithCSRF(t, handler, http.MethodPost, "/api/v1/admin/users", account, cookie, csrf)
	if createdResponse.Code != http.StatusCreated {
		t.Fatalf("create account status = %d; body = %s", createdResponse.Code, createdResponse.Body.String())
	}
	var user auth.UserView
	decodeResponse(t, createdResponse, &user)
	_, token, err := authManager.CreateAPIToken(t.Context(), user.ID, "automation")
	if err != nil {
		t.Fatal(err)
	}

	userPath := "/api/v1/admin/users/" + user.ID
	if response := performJSONRequest(t, handler, http.MethodDelete, userPath, nil, cookie); response.Code != http.StatusForbidden {
		t.Fatalf("delete without csrf status = %d, want 403", response.Code)
	}
	// The signed-in administrator is also the protected bootstrap account.
	if response := sendWithCSRF(t, handler, http.MethodDelete, "/api/v1/admin/users/"+verified.Session.UserID, nil, cookie, csrf); response.Code != http.StatusForbidden {
		t.Fatalf("self delete status = %d, want 403", response.Code)
	}
	if response := sendWithCSRF(t, handler, http.MethodDelete, userPath, nil, cookie, csrf); response.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204; body = %s", response.Code, response.Body.String())
	}
	if response := sendWithCSRF(t, handler, http.MethodDelete, userPath, nil, cookie, csrf); response.Code != http.StatusNotFound {
		t.Fatalf("repeated delete status = %d, want 404", response.Code)
	}
	if _, valid := authManager.APITokenPrincipal(token); valid {
		t.Fatal("API token of a deleted account still resolves")
	}
	loginResponse := performJSONRequest(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "leaver", "password": leaverPassword,
	}, nil)
	if loginResponse.Code != http.StatusUnauthorized {
		t.Fatalf("deleted account login status = %d, want 401", loginResponse.Code)
	}
}
