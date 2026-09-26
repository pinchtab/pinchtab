package actions

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func recordStartCommand(tab string) *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Flags().Int("fps", 5, "")
	cmd.Flags().Int("quality", 80, "")
	cmd.Flags().Float64("scale", 1.0, "")
	cmd.Flags().String("tab", "", "")
	_ = cmd.Flags().Set("tab", tab)
	return cmd
}

func TestRecordStartPrintsOnlyItsOwnLine(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := newMockServer()
	defer m.close()
	m.responses["POST /record/start"] = mockResponse{statusCode: 200, body: `{"format":"gif","fps":5,"tabId":"t1","status":"recording"}`}

	out := captureStdout(t, func() {
		RecordStart(m.server.Client(), m.base(), "", recordStartCommand("t1"), []string{"r.gif"})
	})
	if strings.Count(strings.TrimSpace(out), "\n") != 0 || !strings.Contains(out, "Recording started") {
		t.Fatalf("stdout must be the single status line, got %q", out)
	}
	if strings.Contains(out, `"status"`) {
		t.Fatalf("stdout must not also carry the JSON reply, got %q", out)
	}
}
