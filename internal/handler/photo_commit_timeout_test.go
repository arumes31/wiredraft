package handler

import (
	"testing"

	"wiredraft/internal/media"
)

func TestPendingUploadsStayYoungerThanTheMediaSweepAge(t *testing.T) {
	t.Parallel()
	if pending := uploadReadTimeout + photoCommitTimeout; pending >= media.SweepMinAge/2 {
		t.Fatalf("an upload can stay uncommitted for %s; the media sweep deletes unreferenced files after %s", pending, media.SweepMinAge)
	}
}
