// gotest 运行 go test -json，把可读输出转发出去，并在失败时追加按包、按测试的摘要。
// 包失败但没有失败用例时，摘要还会列出一开始就没跑完的用例与该包最后的输出。
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
)

// 写日志失败无法再报告，摘要本身不能因此改变退出码。
func writef(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

func writeln(w io.Writer, args ...any) {
	_, _ = fmt.Fprintln(w, args...)
}

func writeText(w io.Writer, text string) {
	_, _ = fmt.Fprint(w, text)
}

// lockedWriter 让转发 go test 的 stdout 与 stderr 的两个 goroutine 可以写同一个目标。
type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

const (
	maxTestOutputLines    = 200
	maxPackageOutputLines = 40
	maxBuildOutputLines   = 100
	maxStderrLines        = 20
	maxScanTokenBytes     = 4 * 1024 * 1024
)

type event struct {
	Action      string `json:"Action"`
	Package     string `json:"Package"`
	Test        string `json:"Test"`
	Output      string `json:"Output"`
	ImportPath  string `json:"ImportPath"`
	FailedBuild string `json:"FailedBuild"`
}

type lineRing struct {
	lines   []string
	limit   int
	dropped bool
}

func (r *lineRing) add(line string) {
	r.lines = append(r.lines, line)
	if len(r.lines) > r.limit {
		r.lines = r.lines[len(r.lines)-r.limit:]
		r.dropped = true
	}
}

func (r *lineRing) writeTo(w io.Writer, indent string) {
	if r == nil || len(r.lines) == 0 {
		return
	}
	if r.dropped {
		writef(w, "%s... (earlier lines omitted)\n", indent)
	}
	for _, line := range r.lines {
		writef(w, "%s%s", indent, line)
		if !strings.HasSuffix(line, "\n") {
			writeln(w)
		}
	}
}

type pkgState struct {
	name        string
	started     bool
	result      string
	buildKey    string
	failedTests []string
	failedSet   map[string]bool
	startedTest map[string]bool
	order       []string
	output      lineRing
}

func newPkgState(name string) *pkgState {
	return &pkgState{
		name:        name,
		failedSet:   map[string]bool{},
		startedTest: map[string]bool{},
		output:      lineRing{limit: maxPackageOutputLines},
	}
}

type report struct {
	pkgs       map[string]*pkgState
	order      []string
	buffers    map[string]*lineRing
	build      map[string]*lineRing
	malformed  []string
	stderrTail lineRing
	verbose    bool
	mu         sync.Mutex
}

func newReport(verbose bool) *report {
	return &report{
		pkgs:       map[string]*pkgState{},
		buffers:    map[string]*lineRing{},
		build:      map[string]*lineRing{},
		stderrTail: lineRing{limit: maxStderrLines},
		verbose:    verbose,
	}
}

func (r *report) pkg(name string) *pkgState {
	if p, ok := r.pkgs[name]; ok {
		return p
	}
	p := newPkgState(name)
	r.pkgs[name] = p
	r.order = append(r.order, name)
	return p
}

func (r *report) testBuffer(key string) *lineRing {
	if b, ok := r.buffers[key]; ok {
		return b
	}
	b := &lineRing{limit: maxTestOutputLines}
	r.buffers[key] = b
	return b
}

func (r *report) buildBuffer(key string) *lineRing {
	if b, ok := r.build[key]; ok {
		return b
	}
	b := &lineRing{limit: maxBuildOutputLines}
	r.build[key] = b
	return b
}

func (r *report) addMalformed(line string) {
	r.malformed = append(r.malformed, line)
	if len(r.malformed) > maxStderrLines {
		r.malformed = r.malformed[len(r.malformed)-maxStderrLines:]
	}
}

func testKey(pkg, test string) string {
	return pkg + "\x00" + test
}

func isTestFrame(line string) bool {
	for _, prefix := range []string{"=== RUN   ", "=== PAUSE ", "=== CONT  "} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func (r *report) consume(line string, stdout, stderr io.Writer) {
	var ev event
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		r.addMalformed(line)
		writef(stderr, "[gotest] malformed JSON: %s\n", line)
		return
	}

	switch ev.Action {
	case "start":
		p := r.pkg(ev.Package)
		p.started = true
	case "run":
		p := r.pkg(ev.Package)
		if !p.startedTest[ev.Test] {
			p.startedTest[ev.Test] = true
			p.order = append(p.order, ev.Test)
		}
	case "output":
		p := r.pkg(ev.Package)
		// 归到用例名下的输出也算包的最后输出：包失败却没有失败的用例时，线索往往在这里。
		if !isTestFrame(ev.Output) {
			p.output.add(ev.Output)
		}
		if ev.Test != "" {
			if r.verbose {
				writeText(stdout, ev.Output)
				return
			}
			r.testBuffer(testKey(ev.Package, ev.Test)).add(ev.Output)
			return
		}
		if r.verbose || (ev.Output != "PASS\n" && strings.TrimSpace(ev.Output) != "") {
			writeText(stdout, ev.Output)
		}
	case "pass", "skip":
		p := r.pkg(ev.Package)
		if ev.Test == "" {
			p.result = ev.Action
			return
		}
		delete(p.startedTest, ev.Test)
		delete(r.buffers, testKey(ev.Package, ev.Test))
	case "fail":
		p := r.pkg(ev.Package)
		if ev.Test == "" {
			p.result = "fail"
			if ev.FailedBuild != "" {
				p.buildKey = ev.FailedBuild
			}
			return
		}
		delete(p.startedTest, ev.Test)
		if !p.failedSet[ev.Test] {
			p.failedSet[ev.Test] = true
			p.failedTests = append(p.failedTests, ev.Test)
		}
		key := testKey(ev.Package, ev.Test)
		if r.verbose {
			delete(r.buffers, key)
			return
		}
		if b, ok := r.buffers[key]; ok {
			for _, output := range b.lines {
				if !isTestFrame(output) {
					writeText(stdout, output)
				}
			}
			delete(r.buffers, key)
		}
	case "build-output":
		b := r.buildBuffer(ev.ImportPath)
		b.add(ev.Output)
		writeText(stderr, ev.Output)
	case "build-fail":
		r.buildBuffer(ev.ImportPath)
	}
}

func (r *report) failedPackages() []*pkgState {
	failed := make([]*pkgState, 0, len(r.order))
	for _, name := range r.order {
		p := r.pkgs[name]
		if p.result == "fail" || (p.started && p.result == "") {
			failed = append(failed, p)
		}
	}
	return failed
}

func (r *report) hasFailure() bool {
	return len(r.failedPackages()) > 0 || len(r.malformed) > 0
}

func (r *report) summary(w io.Writer) {
	failed := r.failedPackages()
	if len(failed) == 0 && len(r.malformed) == 0 {
		return
	}

	writeln(w, "\n================ go test failure summary ================")
	if len(r.malformed) > 0 {
		writef(w, "malformed JSON lines: %d (the run is treated as failed)\n", len(r.malformed))
		for _, line := range r.malformed {
			writef(w, "  %s\n", strings.TrimRight(line, "\r\n"))
		}
	}
	for _, p := range failed {
		writef(w, "FAIL\t%s\n", p.name)
		if p.result == "" {
			writeln(w, "  package never reported a result")
		}
		if len(p.failedTests) > 0 {
			for _, test := range p.failedTests {
				writef(w, "  failed test: %s\n", test)
			}
		}
		unfinished := make([]string, 0, len(p.order))
		for _, test := range p.order {
			if p.startedTest[test] {
				unfinished = append(unfinished, test)
			}
		}
		sort.Strings(unfinished)
		if len(p.failedTests) > 0 && len(unfinished) == 0 {
			continue
		}
		if len(p.failedTests) == 0 {
			writeln(w, "  package failed without a failed test")
		}
		if len(unfinished) == 0 {
			writeln(w, "  started but never finished: (none recorded)")
		} else {
			writef(w, "  started but never finished: %s\n", strings.Join(unfinished, ", "))
		}
		writeln(w, "  last output:")
		if p.buildKey != "" {
			r.build[p.buildKey].writeTo(w, "    ")
		}
		p.output.writeTo(w, "    ")
		printedUnfinished := false
		for _, test := range unfinished {
			b := r.buffers[testKey(p.name, test)]
			if b == nil {
				continue
			}
			var body strings.Builder
			for _, output := range b.lines {
				if !isTestFrame(output) {
					body.WriteString(output)
				}
			}
			if strings.TrimSpace(body.String()) == "" {
				continue
			}
			if !printedUnfinished {
				writeln(w, "  unfinished test output:")
				printedUnfinished = true
			}
			writef(w, "    %s:\n", test)
			for _, line := range strings.Split(strings.TrimRight(body.String(), "\n"), "\n") {
				writef(w, "      %s\n", line)
			}
		}
	}
	if len(failed) == 0 && len(r.stderrTail.lines) > 0 {
		writeln(w, "go test produced no package failure; last stderr:")
		r.stderrTail.writeTo(w, "  ")
	}
}

func runIn(name string, args []string, dir string, stdout, stderr io.Writer, env []string) int {
	var writeMu sync.Mutex
	stdout, stderr = lockedWriter{&writeMu, stdout}, lockedWriter{&writeMu, stderr}

	verbose := false
	for _, arg := range args {
		if arg == "-v" || arg == "-test.v" || arg == "--v" {
			verbose = true
		}
	}
	report := newReport(verbose)

	cmdArgs := append([]string{"test", "-json"}, args...)
	cmd := exec.Command(name, cmdArgs...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		writef(stderr, "[gotest] cannot read go test stdout: %v\n", err)
		return 1
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		writef(stderr, "[gotest] cannot read go test stderr: %v\n", err)
		return 1
	}
	if err := cmd.Start(); err != nil {
		writef(stderr, "[gotest] cannot start go test: %v\n", err)
		return 1
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		scanner := bufio.NewScanner(stdoutPipe)
		scanner.Buffer(make([]byte, 64*1024), maxScanTokenBytes)
		for scanner.Scan() {
			report.consume(scanner.Text(), stdout, stderr)
		}
		if err := scanner.Err(); err != nil {
			report.addMalformed(fmt.Sprintf("unreadable go test JSON: %v", err))
			writef(stderr, "[gotest] unreadable go test JSON: %v\n", err)
			_, _ = io.Copy(io.Discard, stdoutPipe)
		}
	}()
	go func() {
		defer wg.Done()
		scanner := bufio.NewScanner(stderrPipe)
		scanner.Buffer(make([]byte, 64*1024), maxScanTokenBytes)
		for scanner.Scan() {
			line := scanner.Text()
			report.mu.Lock()
			report.stderrTail.add(line + "\n")
			report.mu.Unlock()
			writeln(stderr, line)
		}
		if err := scanner.Err(); err != nil {
			report.mu.Lock()
			report.stderrTail.add(fmt.Sprintf("unreadable go test stderr: %v\n", err))
			report.mu.Unlock()
			_, _ = io.Copy(io.Discard, stderrPipe)
		}
	}()
	wg.Wait()

	waitErr := cmd.Wait()
	code := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code = exitErr.ExitCode()
			if code < 0 {
				code = 1
			}
		} else {
			writef(stderr, "[gotest] go test did not finish: %v\n", waitErr)
			code = 1
		}
	}

	report.summary(stdout)
	if report.hasFailure() && code == 0 {
		code = 1
	}
	if len(report.malformed) > 0 && code == 0 {
		code = 1
	}
	return code
}

func main() {
	os.Exit(runIn("go", os.Args[1:], "", os.Stdout, os.Stderr, nil))
}
