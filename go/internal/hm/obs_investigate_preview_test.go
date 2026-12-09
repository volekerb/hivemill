package hm

import (
	"net/http"
	"os"
	"testing"
)

// Optional local preview uses synthetic fixtures, never factory data.
func TestInvestigationPreview(t *testing.T) {
	if os.Getenv("OBS_INVESTIGATION_PREVIEW") != "1" {
		t.Skip("set OBS_INVESTIGATION_PREVIEW=1 for the local fixture server")
	}
	demo := shotDemo(t)
	t.Log("Synthetic investigation preview on localhost:18466/task?k=box-a%2FT-107&view=investigate")
	if err := http.ListenAndServe("127.0.0.1:18466", demo.h); err != nil {
		t.Fatal(err)
	}
}
