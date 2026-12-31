package main

import (
	"strings"
	"testing"
)

func TestWaitCommandRefusesTwoConditionsBeforeAnyRequest(t *testing.T) {
	defer func() {
		f := waitCmd.Flags().Lookup("text")
		_ = f.Value.Set("")
		f.Changed = false
	}()
	if err := waitCmd.Flags().Set("text", "a"); err != nil {
		t.Fatal(err)
	}

	err := waitCmd.ValidateArgs([]string{"#x"})
	if err == nil || !strings.Contains(err.Error(), "--text") {
		t.Errorf("wait '#x' --text a: ValidateArgs = %v, want a usage error naming --text", err)
	}
	if err := waitCmd.ValidateArgs(nil); err != nil {
		t.Errorf("wait --text a alone was refused: %v", err)
	}
}
