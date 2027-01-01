package desktop

import (
	"os"
	"testing"

	"losute/internal/profile"
)

func TestAccountPicture(t *testing.T) {
	if os.Getenv("LOSUTE_TEST_AVATAR") != "1" {
		t.Skip("requires an account with a local Windows picture")
	}
	if DisplayName() == "" {
		t.Fatal("missing account name")
	}
	if !profile.Valid(Avatar()) {
		t.Fatal("cannot obtain a Windows picture")
	}
}
