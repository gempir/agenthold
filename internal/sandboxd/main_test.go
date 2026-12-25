package sandboxd

import (
	"os"
	"testing"

	"github.com/gempir/agenthold/internal/testgit"
)

func TestMain(m *testing.M) {
	testgit.SkipXcrun()
	os.Exit(m.Run())
}
