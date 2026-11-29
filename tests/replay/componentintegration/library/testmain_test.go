package library_test

import (
	"os"
	"testing"

	"github.com/zoumo/agent-sdk-go/tests/replay/internal/replaylibrary"
)

func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && os.Args[1] == "library-record-peer" {
		os.Exit(replaylibrary.LibraryRecordPeer(os.Args[2:]))
	}
	os.Exit(m.Run())
}
