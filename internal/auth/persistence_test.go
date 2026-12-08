package auth

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

func TestPersistentStateVersionThreePreservesGuestMigrationHintsUntilRetired(t *testing.T) {
	t.Parallel()
	legacy := []byte(`{
  "version": 3,
  "guestWorkspaceInitialized": true,
  "guestTopologyIds": ["default-map", "guest-map"],
  "guestOrganizationId": "org-guest",
  "users": []
}`)
	state, migrated, _, err := decodePostgresState(3, legacy, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if !migrated || state.Version != authStateVersion ||
		state.GuestOrganizationID != testGuestOrganizationID ||
		!state.LegacyGuestWorkspaceInitialized ||
		!slices.Equal(state.LegacyGuestTopologyIDs, []string{"default-map", "guest-map"}) {
		t.Fatalf("migrated state = %#v, migrated = %v", state, migrated)
	}
	hints := preflight(state)
	if hints.GuestOrganizationID != testGuestOrganizationID ||
		!slices.Equal(hints.LegacyGuestTopologyIDs, []string{"default-map", "guest-map"}) {
		t.Fatalf("preflight = %#v", hints)
	}
	if !retireLegacyGuestTopologyIDs(&state) || retireLegacyGuestTopologyIDs(&state) {
		t.Fatal("retiring legacy Guest topology IDs was not idempotent")
	}

	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("guestTopologyIds")) ||
		bytes.Contains(data, []byte("guestWorkspaceInitialized")) {
		t.Fatalf("retired Guest allowlist remains persisted: %s", data)
	}
}

func TestPersistentStateVersionOneMigration(t *testing.T) {
	passwordHash, err := hashPassword(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	state := persistentState{Version: 1, Users: []persistedUser{{
		ID: "legacy-user", Username: "Legacy User", UsernameKey: "legacy user",
		Role: RoleUser, PasswordHash: passwordHash, LegacyOrganizations: []string{"Vienna"},
	}}}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	loaded, migrated, _, err := decodePostgresState(1, data, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if !migrated || loaded.Version != 2 || loaded.Users[0].AuthSource != AuthSourceLocal {
		t.Fatalf("migrated state = %#v, migrated = %v", loaded, migrated)
	}
	catalog, err := newOrganizationCatalog([]OrganizationRef{{ID: "org-vienna", Name: "Vienna"}})
	if err != nil {
		t.Fatal(err)
	}
	organizationMigrated, err := migrateOrganizationAssignments(&loaded, catalog)
	if err != nil || !organizationMigrated {
		t.Fatalf("organization migration = %v, error = %v", organizationMigrated, err)
	}
	if err := validatePersistentState(loaded, make([]byte, 32), catalog); err != nil {
		t.Fatal(err)
	}
	// Saved state always carries the current version.
	loaded.Version = authStateVersion
	data, err = json.Marshal(loaded)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, migratedAgain, _, err := decodePostgresState(authStateVersion, data, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if migratedAgain || reloaded.Version != authStateVersion || reloaded.Users[0].PasswordHash != passwordHash ||
		len(reloaded.Users[0].LegacyOrganizations) != 0 ||
		len(reloaded.Users[0].OrganizationIDs) != 1 || reloaded.Users[0].OrganizationIDs[0] != "org-vienna" {
		t.Fatalf("durable state = %#v, migrated again = %v", reloaded, migratedAgain)
	}
}

func TestPreflightNormalizesLegacyHints(t *testing.T) {
	t.Parallel()
	state := persistentState{
		Version: 2, GuestOrganizationID: testGuestOrganizationID,
		LegacyGuestTopologyIDs: []string{" guest-map ", "guest-map"}, Users: []persistedUser{
			{LegacyOrganizations: []string{" Vienna ", "Berlin"}},
			{LegacyOrganizations: []string{"vienna"}},
		}}
	hints := preflight(state)
	if !slices.Equal(hints.LegacyOrganizationNames, []string{"Berlin", "Vienna"}) ||
		hints.GuestOrganizationID != testGuestOrganizationID ||
		!slices.Equal(hints.LegacyGuestTopologyIDs, []string{"guest-map"}) {
		t.Fatalf("preflight = %#v", hints)
	}
}
