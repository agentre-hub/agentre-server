package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFixtureModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/gotestfixture\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRunInPassingModuleIsShortAndAcceptsCoverProfile(t *testing.T) {
	dir := writeFixtureModule(t, map[string]string{
		"pass/p_test.go": `package pass

import "testing"

func TestPass(t *testing.T) {
	t.Log("hidden pass output")
}
`,
	})
	var stdout, stderr bytes.Buffer
	code := runIn("go", []string{"-count=1", "-coverprofile=coverage.out", "./..."}, dir, &stdout, &stderr, nil)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "ok") {
		t.Fatalf("stdout has no package result:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), "hidden pass output") || strings.Contains(stdout.String(), "=== RUN") {
		t.Fatalf("passing run is not short:\n%s", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "coverage.out")); err != nil {
		t.Fatalf("coverage profile was not written: %v", err)
	}
}

func TestRunInFailureSummaryCoversEveryFailureShape(t *testing.T) {
	dir := writeFixtureModule(t, map[string]string{
		"pass/p_test.go": `package pass

import "testing"

func TestPass(t *testing.T) {}
`,
		"fail/p_test.go": `package fail

import "testing"

func TestFail(t *testing.T) { t.Error("fail boom") }

func TestSub(t *testing.T) {
	t.Run("child", func(t *testing.T) { t.Fatal("sub boom") })
}
`,
		"buildfail/b.go": `package buildfail

func broken() { missingSymbol }
`,
		"panicpkg/p_test.go": `package panicpkg

import "testing"

func TestPanic(t *testing.T) { panic("panic boom") }
`,
		"exitmain/p_test.go": `package exitmain

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) { os.Exit(1) }

func TestNever(t *testing.T) {}
`,
		"kill/p_test.go": `package kill

import (
	"os"
	"syscall"
	"testing"
)

func TestKill(t *testing.T) {
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
}
`,
	})
	var stdout, stderr bytes.Buffer
	code := runIn("go", []string{"-count=1", "./..."}, dir, &stdout, &stderr, nil)
	if code == 0 {
		t.Fatalf("exit code = 0, want non-zero\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}

	out := stdout.String()
	summaryAt := strings.LastIndex(out, "go test failure summary")
	if summaryAt < 0 {
		t.Fatalf("no failure summary in stdout:\n%s\nstderr:\n%s", out, stderr.String())
	}
	summary := out[summaryAt:]

	for _, want := range []string{
		"FAIL\texample.com/gotestfixture/fail",
		"failed test: TestFail",
		"failed test: TestSub/child",
		"FAIL\texample.com/gotestfixture/buildfail",
		"missingSymbol",
		"FAIL\texample.com/gotestfixture/panicpkg",
		"failed test: TestPanic",
		"FAIL\texample.com/gotestfixture/exitmain",
		"package failed without a failed test",
		"exit status 1",
		"FAIL\texample.com/gotestfixture/kill",
		"started but never finished: TestKill",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary does not contain %q\nsummary:\n%s", want, summary)
		}
	}
}

func TestRunInTimeoutHasUsefulSummary(t *testing.T) {
	dir := writeFixtureModule(t, map[string]string{
		"timeout/p_test.go": `package timeout

import (
	"testing"
	"time"
)

func TestHang(t *testing.T) { time.Sleep(5 * time.Second) }
`,
	})
	var stdout, stderr bytes.Buffer
	code := runIn("go", []string{"-count=1", "-timeout=500ms", "./..."}, dir, &stdout, &stderr, nil)
	if code == 0 {
		t.Fatalf("exit code = 0, want non-zero\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}
	out := stdout.String()
	summaryAt := strings.LastIndex(out, "go test failure summary")
	if summaryAt < 0 {
		t.Fatalf("no failure summary in stdout:\n%s\nstderr:\n%s", out, stderr.String())
	}
	summary := out[summaryAt:]
	if !strings.Contains(summary, "FAIL\texample.com/gotestfixture/timeout") || !strings.Contains(summary, "test timed out") {
		t.Fatalf("timeout summary does not name the package and reason:\n%s", summary)
	}
}

func TestRunInMalformedJSONFailsEvenWhenTheChildSucceeds(t *testing.T) {
	dir := t.TempDir()
	fakeGo := filepath.Join(dir, "go")
	script := `#!/bin/sh
printf '%s\n' '{"Action":"start","Package":"example.com/fake"}'
printf '%s\n' 'this is not JSON'
printf '%s\n' '{"Action":"pass","Package":"example.com/fake"}'
exit 0
`
	if err := os.WriteFile(fakeGo, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runIn(fakeGo, []string{"./..."}, dir, &stdout, &stderr, nil)
	if code == 0 {
		t.Fatalf("exit code = 0, want non-zero\nstdout:\n%s", stdout.String())
	}
	out := stdout.String()
	summaryAt := strings.LastIndex(out, "go test failure summary")
	if summaryAt < 0 {
		t.Fatalf("no failure summary in stdout:\n%s\nstderr:\n%s", out, stderr.String())
	}
	summary := out[summaryAt:]
	if !strings.Contains(summary, "malformed") || !strings.Contains(summary, "this is not JSON") {
		t.Fatalf("summary does not identify malformed input:\n%s", summary)
	}
}

// 包失败、却没有失败的用例时，唯一的线索往往是某个已通过用例最后打印的内容：
// 摘要必须带上它，而不只是归到包名下的那几行。
func TestRunInFailureWithoutAFailedTestKeepsTheLastTestOutput(t *testing.T) {
	dir := writeFixtureModule(t, map[string]string{
		"late/p_test.go": `package late

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) { m.Run(); os.Exit(1) }

func TestPrints(t *testing.T) { fmt.Println("last line from a passing test") }
`,
	})
	var stdout, stderr bytes.Buffer
	if code := runIn("go", []string{"-count=1", "./..."}, dir, &stdout, &stderr, nil); code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout:\n%s", code, stdout.String())
	}
	out := stdout.String()
	summary := out[max(strings.LastIndex(out, "go test failure summary"), 0):]
	for _, want := range []string{"package failed without a failed test", "last line from a passing test"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary does not contain %q\nsummary:\n%s", want, summary)
		}
	}
}
