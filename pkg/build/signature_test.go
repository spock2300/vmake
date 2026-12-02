package build

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spock2300/vmake/internal/jsonio"
)

func TestActionRecordRejectsOldCorruptAndIncompleteOutputs(t *testing.T) {
	dir := t.TempDir()
	writeAssemblyFixture(t, dir, "input", "input")
	writeAssemblyFixture(t, dir, "output", "output")
	recordPath := filepath.Join(dir, "action.json")
	inputs, outputs := []string{"input"}, []string{"output"}
	if err := saveActionRecord(nil, recordPath, "signature", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); err != nil {
		t.Fatal(err)
	}
	if !checkAction(nil, recordPath, "signature", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}).UpToDate {
		t.Fatal("successful action rejected")
	}
	var record actionRecord
	if err := jsonio.Load(recordPath, &record); err != nil {
		t.Fatal(err)
	}
	record.Version = actionRecordVersion - 1
	if err := jsonio.Save(recordPath, record); err != nil {
		t.Fatal(err)
	}
	if checkAction(nil, recordPath, "signature", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}).UpToDate {
		t.Fatal("old action record reused")
	}
	if err := os.WriteFile(recordPath, []byte("{incomplete"), 0644); err != nil {
		t.Fatal(err)
	}
	if checkAction(nil, recordPath, "signature", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}).UpToDate {
		t.Fatal("corrupt action record reused")
	}
	if err := saveActionRecord(nil, recordPath, "signature", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "output")); err != nil {
		t.Fatal(err)
	}
	if checkAction(nil, recordPath, "signature", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}).UpToDate {
		t.Fatal("missing output reused")
	}
}

func TestActionDecisionReasons(t *testing.T) {
	dir := t.TempDir()
	writeAssemblyFixture(t, dir, "input", "input")
	writeAssemblyFixture(t, dir, "output", "output")
	recordPath := filepath.Join(dir, "action.json")
	inputs, outputs := []string{"input"}, []string{"output"}

	if got := checkAction(nil, recordPath, "sig", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); got.UpToDate || got.Reason != "no action record" {
		t.Fatalf("missing record decision = %+v", got)
	}
	if err := saveActionRecord(nil, recordPath, "sig", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); err != nil {
		t.Fatal(err)
	}
	if got := checkAction(nil, recordPath, "other", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); got.UpToDate || got.Reason != "command, tool or environment changed" {
		t.Fatalf("signature decision = %+v", got)
	}
	if got := checkAction(nil, recordPath, "sig", "", "", dir, actionFiles{Inputs: inputs, Outputs: []string{"missing"}}); got.UpToDate || got.Reason != "output missing or unreadable" {
		t.Fatalf("missing output decision = %+v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "input"), []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := checkAction(nil, recordPath, "sig", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); got.UpToDate || got.Reason != "inputs changed" {
		t.Fatalf("changed input decision = %+v", got)
	}
}

func TestCachedActionDetectsRewrittenInput(t *testing.T) {
	dir := t.TempDir()
	writeAssemblyFixture(t, dir, "input", "input")
	writeAssemblyFixture(t, dir, "output", "output")
	recordPath := filepath.Join(dir, "action.json")
	inputs, outputs := []string{"input"}, []string{"output"}
	cache := newFileHashCache()
	if err := saveActionRecord(cache, recordPath, "sig", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); err != nil {
		t.Fatal(err)
	}
	if !checkAction(cache, recordPath, "sig", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}).UpToDate {
		t.Fatal("unchanged action rejected through cache")
	}
	if err := os.WriteFile(filepath.Join(dir, "input"), []byte("other"), 0644); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(dir, "input"), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if got := checkAction(cache, recordPath, "sig", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); got.UpToDate || got.Reason != "inputs changed" {
		t.Fatalf("rewritten input decision through cache = %+v", got)
	}
}

func TestActionOutputUsesStatIdentity(t *testing.T) {
	dir := t.TempDir()
	writeAssemblyFixture(t, dir, "input", "input")
	writeAssemblyFixture(t, dir, "output", "output")
	recordPath := filepath.Join(dir, "action.json")
	inputs, outputs := []string{"input"}, []string{"output"}
	if err := saveActionRecord(nil, recordPath, "sig", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "output")
	info, err := os.Stat(output)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("output"), 0644); err != nil {
		t.Fatal(err)
	}
	stamp := info.ModTime().Add(time.Minute)
	if err := os.Chtimes(output, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if got := checkAction(nil, recordPath, "sig", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); got.UpToDate || got.Reason != "outputs changed" {
		t.Fatalf("rewritten output decision = %+v", got)
	}
}

func TestActionInputStaysContentAddressed(t *testing.T) {
	dir := t.TempDir()
	writeAssemblyFixture(t, dir, "input", "input")
	writeAssemblyFixture(t, dir, "output", "output")
	recordPath := filepath.Join(dir, "action.json")
	inputs, outputs := []string{"input"}, []string{"output"}
	if err := saveActionRecord(nil, recordPath, "sig", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "input")
	info, err := os.Stat(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, []byte("other"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(input, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := checkAction(nil, recordPath, "sig", "", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); got.UpToDate || got.Reason != "inputs changed" {
		t.Fatalf("same-stat input rewrite decision = %+v", got)
	}
}

func TestActionRecordV5ScriptDigestReason(t *testing.T) {
	if actionRecordVersion != 5 {
		t.Fatalf("actionRecordVersion = %d, want 5", actionRecordVersion)
	}
	dir := t.TempDir()
	writeAssemblyFixture(t, dir, "input", "input")
	writeAssemblyFixture(t, dir, "output", "output")
	recordPath := filepath.Join(dir, "action.json")
	inputs, outputs := []string{"input"}, []string{"output"}

	if err := saveActionRecord(nil, recordPath, "sig", "digest-v1", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); err != nil {
		t.Fatal(err)
	}
	var record actionRecord
	if err := jsonio.Load(recordPath, &record); err != nil {
		t.Fatal(err)
	}
	if record.Version != 5 || record.ScriptDigest != "digest-v1" {
		t.Fatalf("saved record = %+v, want Version=5 ScriptDigest=digest-v1", record)
	}
	if got := checkAction(nil, recordPath, "sig", "digest-v1", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); !got.UpToDate {
		t.Fatalf("same script digest rejected: %+v", got)
	}
	if got := checkAction(nil, recordPath, "sig", "digest-v2", "", dir, actionFiles{Inputs: inputs, Outputs: outputs}); got.UpToDate || got.Reason != "build script or imported helper changed" {
		t.Fatalf("changed script digest decision = %+v, want reason 'build script or imported helper changed'", got)
	}
}

func TestActionRecordV5ActionInputsReason(t *testing.T) {
	dir := t.TempDir()
	writeAssemblyFixture(t, dir, "input", "input")
	writeAssemblyFixture(t, dir, "output", "output")
	recordPath := filepath.Join(dir, "action.json")
	inputs, outputs := []string{"input"}, []string{"output"}

	d1, err := canonicalActionInputsDigest(map[string]any{"b": 2, "a": "x", "list": []string{"p", "q"}})
	if err != nil {
		t.Fatal(err)
	}
	d1SameOrder, err := canonicalActionInputsDigest(map[string]any{"a": "x", "list": []string{"p", "q"}, "b": 2})
	if err != nil {
		t.Fatal(err)
	}
	if d1 == "" || d1 != d1SameOrder {
		t.Fatalf("canonicalActionInputsDigest not deterministic: %q vs %q", d1, d1SameOrder)
	}
	d2, err := canonicalActionInputsDigest(map[string]any{"a": "y", "b": 2, "list": []string{"p", "q"}})
	if err != nil {
		t.Fatal(err)
	}
	if d2 == d1 {
		t.Fatalf("expected different digest for changed action inputs")
	}

	if err := saveActionRecord(nil, recordPath, "sig", "digest-v1", d1, dir, actionFiles{Inputs: inputs, Outputs: outputs}); err != nil {
		t.Fatal(err)
	}
	var record actionRecord
	if err := jsonio.Load(recordPath, &record); err != nil {
		t.Fatal(err)
	}
	if record.Version != 5 || record.ActionInputsDigest != d1 {
		t.Fatalf("saved record = %+v, want Version=5 ActionInputsDigest=%q", record, d1)
	}
	if got := checkAction(nil, recordPath, "sig", "digest-v1", d1, dir, actionFiles{Inputs: inputs, Outputs: outputs}); !got.UpToDate {
		t.Fatalf("same action inputs rejected: %+v", got)
	}
	if got := checkAction(nil, recordPath, "sig-changed", "digest-v1", d2, dir, actionFiles{Inputs: inputs, Outputs: outputs}); got.UpToDate || got.Reason != "action inputs changed" {
		t.Fatalf("changed action inputs decision = %+v, want reason 'action inputs changed'", got)
	}
	if got := checkAction(nil, recordPath, "sig-changed", "digest-v2", d1, dir, actionFiles{Inputs: inputs, Outputs: outputs}); got.UpToDate || got.Reason != "build script or imported helper changed" {
		t.Fatalf("changed script digest decision = %+v, want reason 'build script or imported helper changed'", got)
	}
}
