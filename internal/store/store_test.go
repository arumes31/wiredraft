package store

import (
	"errors"
	"strings"
	"testing"
)

func TestRevisionConflictError(t *testing.T) {
	t.Parallel()
	err := &RevisionConflictError{Expected: 4, Actual: 6}
	if err.Error() != "store: topology revision conflict" {
		t.Fatalf("Error() = %q", err.Error())
	}
	if !errors.Is(err, ErrConflict) {
		t.Fatal("RevisionConflictError must unwrap to ErrConflict")
	}
}

func TestOrganizationNameLimitCountsCharacters(t *testing.T) {
	t.Parallel()
	// 120 three-byte characters: within the database's char_length limit.
	if _, err := normalizeOrganizationName(strings.Repeat("網", 120)); err != nil {
		t.Errorf("120-character name rejected: %v", err)
	}
	if _, err := normalizeOrganizationName(strings.Repeat("網", 121)); err == nil {
		t.Error("121-character name accepted")
	}
}
