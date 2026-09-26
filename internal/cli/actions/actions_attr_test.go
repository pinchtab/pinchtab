package actions

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/cli/output"
	"github.com/spf13/cobra"
)

const attrChildEnv = "PINCHTAB_ATTR_EXIT_CHILD"

var attrChildReplies = map[string]string{
	"present-terse": `{"ref":"e0","name":"href","value":"/docs"}`,
	"null-terse":    `{"ref":"e0","name":"data-k","value":"null"}`,
	"empty-terse":   `{"ref":"e0","name":"alt","value":""}`,
	"missing-terse": `{"ref":"e0","name":"nope","value":null}`,
	"missing-json":  `{"ref":"e0","name":"nope","value":null}`,
}

func runAttrChild(mode string) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, attrChildReplies[mode])
	}))
	defer srv.Close()
	cmd := &cobra.Command{}
	cmd.Flags().Bool("json", strings.HasSuffix(mode, "json"), "")
	cmd.Flags().String("tab", "", "")
	Attr(srv.Client(), srv.URL, "", cmd, []string{"e0", "nope"})
	os.Exit(0)
}

func TestAttrExitsNotFoundForAMissingAttributeAndPrintsAnyPresentValue(t *testing.T) {
	if mode := os.Getenv(attrChildEnv); mode != "" {
		runAttrChild(mode)
		return
	}
	for _, tc := range []struct {
		mode       string
		wantExit   int
		wantOut    string
		wantStderr string
	}{
		{"present-terse", 0, "/docs\n", ""},
		{"null-terse", 0, "null\n", ""},
		{"empty-terse", 0, "\n", ""},
		{"missing-terse", output.ExitNotFound, "", "ERROR: attr: attribute nope not present"},
		{"missing-json", 0, `"value": null`, ""},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			child := exec.Command(os.Args[0], "-test.run=TestAttrExitsNotFoundForAMissingAttributeAndPrintsAnyPresentValue", "-test.timeout=60s") // #nosec G204 -- re-executes this test binary.
			child.Env = append(os.Environ(), attrChildEnv+"="+tc.mode)
			var stdout, stderr bytes.Buffer
			child.Stdout = &stdout
			child.Stderr = &stderr
			exitCode := 0
			var exitErr *exec.ExitError
			if err := child.Run(); errors.As(err, &exitErr) {
				exitCode = exitErr.ExitCode()
			} else if err != nil {
				t.Fatalf("child failed to run: %v", err)
			}
			if exitCode != tc.wantExit {
				t.Fatalf("exit = %d, want %d (stdout=%q stderr=%q)", exitCode, tc.wantExit, stdout.String(), stderr.String())
			}
			if tc.wantExit == 0 && !strings.Contains(stdout.String(), tc.wantOut) {
				t.Errorf("stdout = %q, want it to carry %q", stdout.String(), tc.wantOut)
			}
			if tc.wantExit != 0 && stdout.Len() != 0 {
				t.Errorf("a refused attr still printed %q", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Errorf("stderr = %q, want %q", stderr.String(), tc.wantStderr)
			}
		})
	}
}
