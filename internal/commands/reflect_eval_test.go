package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atmin/memcore/internal/archive"
	"github.com/atmin/memcore/internal/thinking"
)

// evalTrap returns the URL of a server that fails the test when a request reaches it: the check of a test runs a
// fake agent, so no request may leave it.
func evalTrap(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a request reached the server: %s %s", r.Method, r.URL.Path)
		http.Error(w, "no", http.StatusTeapot)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// evalClock makes each call of the agent take 30 seconds, as the check measures it.
func evalClock(t *testing.T) {
	t.Helper()
	prev := clock
	t.Cleanup(func() { clock = prev })
	ticks := 0
	clock = func() time.Time {
		ticks++
		return reflectNow.Add(time.Duration(ticks/2) * 30 * time.Second)
	}
}

// The times of the lines of passFixture: three of s-first, and one of s-second.
var (
	evalRetry  = passOld.Format(time.RFC3339)
	evalPush   = passOld.Add(time.Minute).Format(time.RFC3339)
	evalSmall  = passOld.Add(2 * time.Minute).Format(time.RFC3339)
	evalSecond = passOld.Add(time.Hour).Format(time.RFC3339)
)

// evalRecord returns a record of a pass on the store over the transcript of session in passFixture, which read lines.
func evalRecord(session string, lines int, corrections ...reflectCorrection) reflectRecord {
	return reflectRecord{Session: session, File: "claude/p1/" + session + ".jsonl", Lines: lines, Level: "~/dev",
		Time: reflectNow.Format(time.RFC3339), Agent: "claude", Model: "sonnet", Corrections: corrections}
}

// evalAgent replaces the headless agent with extract and judge, which answer by the request. It returns the
// requests. Each reply reports a token for each two bytes of the prompt and the input, and 10 tokens of answer.
func evalAgent(t *testing.T, extract, judge func(req thinking.Request) (string, error)) *[]thinking.Request {
	t.Helper()
	var calls []thinking.Request
	prev := thinking.Run
	t.Cleanup(func() { thinking.Run = prev })
	thinking.Run = func(req thinking.Request) (thinking.Reply, error) {
		calls = append(calls, req)
		answer := extract
		if strings.Contains(req.Schema, `"findings"`) {
			answer = judge
		}
		out, err := answer(req)
		if err != nil {
			return thinking.Reply{}, err
		}
		return thinking.Reply{Output: []byte(out), In: (len(req.Prompt) + len(req.Input)) / 2, Out: 10}, nil
	}
	return &calls
}

// noCorrections is an extraction that finds nothing.
func noCorrections(thinking.Request) (string, error) { return `{"corrections":[]}`, nil }

// evalResults returns the lines of results.jsonl in the folder dir.
func evalResults(t *testing.T, dir string) []evalResult {
	t.Helper()
	var results []evalResult
	for _, l := range strings.Split(strings.TrimSpace(readT(t, filepath.Join(dir, "results.jsonl"))), "\n") {
		var r evalResult
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			t.Fatal(err)
		}
		results = append(results, r)
	}
	return results
}

// wantReport checks that the report holds each of lines.
func wantReport(t *testing.T, report string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains(report, l) {
			t.Errorf("the report lacks %q:\n%s", l, report)
		}
	}
}

func TestReflectEvalExtract(t *testing.T) {
	// The extraction of the report: s-first gives a found line, an extra line and a quote that matches no line.
	extract := func(req thinking.Request) (string, error) {
		if strings.Contains(req.Input, `"session":"s-first"`) {
			return fmt.Sprintf(`{"corrections":[{"time":%q,"quote":"Never push without asking.","summary":"Ask first."},{"time":%q,"quote":"Add a retry.","summary":"Retry fetches."},{"time":%q,"quote":"Never force push.","summary":"Ask  before a force push."}]}`, evalPush, evalRetry, evalPush), nil
		}
		return fmt.Sprintf(`{"corrections":[{"time":%q,"quote":"Rename the flag.","summary":"Name flags well."}]}`, evalSecond), nil
	}
	pushC := reflectCorrection{Time: evalPush, Quote: "Never push without asking.", Summary: "Ask before a push.", Verdict: verdictRetrieval, Path: passMemory}

	t.Run("the report and the results", func(t *testing.T) {
		_, dir, _ := passFixture(t)
		writeRecords(t, dir, []reflectRecord{
			evalRecord("s-first", 3, pushC,
				reflectCorrection{Time: evalSmall, Quote: "Use small commits.", Summary: "Commit small.", Verdict: verdictCapture},
				reflectCorrection{Time: evalSmall, Quote: "small commits.", Summary: "Keep commits small.", Verdict: verdictCapture}),
			evalRecord("s-second", 1, reflectCorrection{Time: evalSecond, Quote: "Rename the flag.", Summary: "Name flags well.", Verdict: verdictBefore}),
		})
		if err := appendAnswersFile(filepath.Join(dir, storeAnswersFile), []reflectAnswer{
			{ID: correctionID("s-first", evalPush, pushC.Quote), Session: "s-first", Time: evalPush, Path: passMemory, Answered: "2026-11-21T10:00:00Z"},
			{ID: correctionID("s-first", evalSmall, "Use small commits."), Session: "s-first", Time: evalSmall, Reason: "No change.", Answered: "2026-11-21T10:00:00Z"},
		}, true); err != nil {
			t.Fatal(err)
		}
		endpoint := evalTrap(t)
		evalClock(t)
		calls := evalAgent(t, extract, nil)
		out := filepath.Join(t.TempDir(), "eval")
		var report bytes.Buffer
		if err := RunReflectEval(ReflectEval{Endpoint: endpoint, Model: "small", Context: 32768, Out: out}, &report); err != nil {
			t.Fatal(err)
		}
		in := 0
		for _, req := range *calls {
			in += (len(req.Prompt) + len(req.Input)) / 2
			if req.Endpoint != endpoint || req.Model != "small" {
				t.Errorf("request with the endpoint %q and the model %q", req.Endpoint, req.Model)
			}
		}
		want := "Model small at " + endpoint + ", with a context of 32768 tokens.\n" +
			"\n" +
			"Extract: 2 records, 0 failed, 0 over the context.\n" +
			"  Recorded lines: 3. Found: 2 (67%). Missed: 1.\n" +
			"  With a document: 1 of 1 found (100%).\n" +
			"  Extra lines: 1.\n" +
			"  Quotes that match no line: 1.\n" +
			fmt.Sprintf("Calls: 2 in 1m00s. Tokens: %d in, 20 out, at 2.0 bytes for a token.\n", in)
		if report.String() != want {
			t.Errorf("report:\n%s\nwant:\n%s", report.String(), want)
		}

		results := evalResults(t, out)
		if len(results) != 2 {
			t.Fatalf("results.jsonl has %d lines, want 2", len(results))
		}
		first := results[0]
		if first.Session != "s-first" || first.File != "claude/p1/s-first.jsonl" || first.Extract == nil {
			t.Fatalf("first result = %+v", first)
		}
		x := first.Extract
		if x.Outcome != evalOK || len(x.Found) != 1 || len(x.Missed) != 1 || len(x.Extra) != 1 {
			t.Fatalf("extract = %+v", x)
		}
		if f := x.Found[0]; f.Time != evalPush || len(f.Recorded) != 1 || f.Recorded[0].Quote != "Never push without asking." || len(f.Local) != 1 || f.Local[0].Summary != "Ask first." {
			t.Errorf("found = %+v", f)
		}
		if m := x.Missed[0]; m.Time != evalSmall || len(m.Recorded) != 2 || len(m.Local) != 0 {
			t.Errorf("missed = %+v, want the line of two recorded corrections", m)
		}
		if e := x.Extra[0]; e.Time != evalRetry || len(e.Recorded) != 0 || len(e.Local) != 1 || e.Local[0].Quote != "Add a retry." {
			t.Errorf("extra = %+v", e)
		}
		if want := []evalUnmatched{{Time: evalPush, Quote: "Never force push.", Summary: "Ask before a force push."}}; !slices.Equal(x.Unmatched, want) {
			t.Errorf("unmatched = %+v, want %+v", x.Unmatched, want)
		}
		if s := results[1]; s.Session != "s-second" || s.Extract == nil || len(s.Extract.Found) != 1 || len(s.Extract.Unmatched) != 0 {
			t.Errorf("second result = %+v", s)
		}
	})

	t.Run("unmatched quotes of a record whose last part fails", func(t *testing.T) {
		_, dir, _ := passFixture(t)
		writeRecords(t, dir, []reflectRecord{evalRecord("s-first", 3, pushC)})
		// The context fits the longest line of s-first, but not the whole transcript, so the extract makes a call
		// for each part. The first part gives a quote that matches no line, and the last part fails.
		header, rest, _ := strings.Cut(archiveText(claudeHeader("s-first"), personLines(passOld, "Add a retry.", "Never push without asking.", "Use small commits.")), "\n")
		longest := 0
		for _, l := range strings.SplitAfter(rest, "\n") {
			longest = max(longest, len(l))
		}
		calls := evalAgent(t, func(req thinking.Request) (string, error) {
			switch {
			case strings.Contains(req.Input, "Use small commits."):
				return "", errors.New("call the local model: it answered 500 Internal Server Error")
			case strings.Contains(req.Input, "Add a retry."):
				return fmt.Sprintf(`{"corrections":[{"time":%q,"quote":"Never force push.","summary":"Ask first."}]}`, evalPush), nil
			}
			return `{"corrections":[]}`, nil
		}, nil)
		out := filepath.Join(t.TempDir(), "eval")
		var report bytes.Buffer
		e := ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: evalReserve + (len(header)+1+longest)/evalBytesPerToken + 1, Out: out}
		if err := RunReflectEval(e, &report); err != nil {
			t.Fatal(err)
		}
		if len(*calls) < 2 {
			t.Fatalf("%d calls, want one for each part", len(*calls))
		}
		wantReport(t, report.String(), "Extract: 1 record, 1 failed, 0 over the context.\n", "  Quotes that match no line: 1.\n")
		r := evalResults(t, out)[0]
		if want := []evalUnmatched{{Time: evalPush, Quote: "Never force push.", Summary: "Ask first."}}; r.Extract.Outcome != evalFailed || !slices.Equal(r.Extract.Unmatched, want) {
			t.Errorf("extract = %+v, want a failure with the unmatched quote", r.Extract)
		}
	})

	// Each case adds one record to the record of s-second, which always gives one found line.
	second := evalRecord("s-second", 1, reflectCorrection{Time: evalSecond, Quote: "Rename the flag.", Summary: "Name flags well.", Verdict: verdictCapture})
	for _, c := range []struct {
		name       string
		record     reflectRecord
		transcript []archive.Line // of the record, when it is not s-first
		context    int
		wantCalls  int // s-second takes one
		wantError  string
		wantLine   string
		outcome    string
	}{
		{"a call that fails", evalRecord("s-first", 3, pushC), nil, 32768, 2,
			"500 Internal Server Error", "Extract: 2 records, 1 failed, 0 over the context.\n", evalFailed},
		// A context of 8192 + 200 tokens leaves 600 bytes for an input.
		{"a line over the context", evalRecord("s-long", 2), personLines(passOld, strings.Repeat("z", 1000)+" Stop.", "Short."), 8392, 1,
			"", "Extract: 2 records, 0 failed, 1 over the context.\n", evalOver},
		{"a key that left the archive", evalRecord("s-gone", 2, pushC), nil, 32768, 1,
			"the archive no longer holds the transcript claude/p1/s-gone.jsonl", "Extract: 2 records, 1 failed, 0 over the context.\n", evalFailed},
		{"a record with more lines than the archive holds", evalRecord("s-first", 4, pushC), nil, 32768, 1,
			"the record read 4 lines of claude/p1/s-first.jsonl, and the archive holds 3", "Extract: 2 records, 1 failed, 0 over the context.\n", evalFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, dir, _ := passFixture(t)
			if c.transcript != nil {
				putTranscript(t, dir, c.record.File, claudeHeader(c.record.Session), c.transcript)
			}
			writeRecords(t, dir, []reflectRecord{c.record, second})
			calls := evalAgent(t, func(req thinking.Request) (string, error) {
				if strings.Contains(req.Input, `"session":"s-second"`) {
					return fmt.Sprintf(`{"corrections":[{"time":%q,"quote":"Rename the flag.","summary":"Name flags."}]}`, evalSecond), nil
				}
				return "", errors.New("call the local model: it answered 500 Internal Server Error")
			}, nil)
			out := filepath.Join(t.TempDir(), "eval")
			var report bytes.Buffer
			if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: c.context, Out: out}, &report); err != nil {
				t.Fatal(err)
			}
			if len(*calls) != c.wantCalls {
				t.Errorf("%d calls, want %d", len(*calls), c.wantCalls)
			}
			wantReport(t, report.String(), c.wantLine, "  Recorded lines: 1. Found: 1 (100%). Missed: 0.\n")
			results := evalResults(t, out)
			if x := results[0].Extract; x.Outcome != c.outcome || !strings.Contains(x.Error, c.wantError) || (c.wantError == "") != (x.Error == "") {
				t.Errorf("extract = %+v, want the outcome %q and an error with %q", x, c.outcome, c.wantError)
			}
			if x := results[1].Extract; x.Outcome != evalOK || len(x.Found) != 1 {
				t.Errorf("the extract of s-second = %+v, want one found line", x)
			}
		})
	}
}

func TestReflectEvalReadsWhatThePassRead(t *testing.T) {
	at := func(d time.Duration) string { return passOld.Add(d).Format(time.RFC3339) }
	you := func(when, text string) archive.Line { return archive.Line{Time: when, Who: "you", Text: text} }
	// A record of the git store carries a blob, and the time of its pass.
	blob := func(passed time.Duration) reflectRecord {
		r := evalRecord("s-cut", 0)
		r.Blob, r.Time = "0123456789abcdef0123456789abcdef01234567", at(passed)
		return r
	}
	for _, c := range []struct {
		name   string
		lines  []archive.Line
		record reflectRecord
		keeps  []string
		drops  []string
	}{
		{"a record with lines and a longer transcript",
			[]archive.Line{you(at(0), "First."), you(at(time.Minute), "Second."), you(at(2*time.Minute), "Third.")},
			evalRecord("s-cut", 2), []string{"First.", "Second."}, []string{"Third."}},
		{"a record with a blob and a line after the time of the record",
			[]archive.Line{you(at(0), "First."), you(at(time.Minute), "Second."), you(at(10*time.Minute), "Third.")},
			blob(5 * time.Minute), []string{"First.", "Second."}, []string{"Third."}},
		{"a line at the time of the record stays",
			[]archive.Line{you(at(0), "First."), you(at(5*time.Minute), "Second.")},
			blob(5 * time.Minute), []string{"First.", "Second."}, nil},
		{"a line with no time takes the time of the line before it",
			[]archive.Line{you("", "Start."), you(at(0), "First."), you("", "After first."), you(at(10*time.Minute), "Third."), you("", "After third.")},
			blob(5 * time.Minute), []string{"Start.", "First.", "After first."}, []string{"Third.", "After third."}},
		{"a line a fraction of a second after the time of the record",
			[]archive.Line{you(at(0), "First."), you(passOld.Add(5*time.Minute+500*time.Millisecond).Format(time.RFC3339Nano), "Second.")},
			blob(5 * time.Minute), []string{"First."}, []string{"Second."}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, dir, _ := passFixture(t)
			putTranscript(t, dir, c.record.File, claudeHeader("s-cut"), c.lines)
			writeRecords(t, dir, []reflectRecord{c.record})
			calls := evalAgent(t, noCorrections, nil)
			if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: 32768, Out: filepath.Join(t.TempDir(), "eval")}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			if len(*calls) != 1 {
				t.Fatalf("%d calls, want 1", len(*calls))
			}
			input := (*calls)[0].Input
			for _, text := range c.keeps {
				if !strings.Contains(input, text) {
					t.Errorf("the input lacks %q:\n%s", text, input)
				}
			}
			for _, text := range c.drops {
				if strings.Contains(input, text) {
					t.Errorf("the input holds %q, which the pass did not read:\n%s", text, input)
				}
			}
		})
	}
}

func TestReflectEvalTakesTheNewestRecord(t *testing.T) {
	_, dir, _ := passFixture(t)
	older := evalRecord("s-first", 2, reflectCorrection{Time: evalPush, Quote: "Never push without asking.", Summary: "Ask before a push.", Verdict: verdictCapture})
	newer := evalRecord("s-first", 3, reflectCorrection{Time: evalSmall, Quote: "Use small commits.", Summary: "Commit small.", Verdict: verdictCapture})
	writeRecords(t, dir, []reflectRecord{older, newer})
	calls := evalAgent(t, func(thinking.Request) (string, error) {
		return fmt.Sprintf(`{"corrections":[{"time":%q,"quote":"Never push without asking.","summary":"Ask first."}]}`, evalPush), nil
	}, nil)
	var report bytes.Buffer
	if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: 32768, Out: filepath.Join(t.TempDir(), "eval")}, &report); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || !strings.Contains((*calls)[0].Input, "Use small commits.") {
		t.Errorf("%d calls, want one that reads the three lines of the newer record", len(*calls))
	}
	wantReport(t, report.String(), "Extract: 1 record, 0 failed, 0 over the context.\n", "  Recorded lines: 1. Found: 0 (0%). Missed: 1.\n", "  Extra lines: 1.\n")
}

func TestReflectEvalRefuses(t *testing.T) {
	_, dir, _ := passFixture(t)
	writeRecords(t, dir, []reflectRecord{evalRecord("s-first", 3)})
	noAgent(t)
	outside := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	full := mkdirT(t, filepath.Join(t.TempDir(), "full"))
	writeT(t, full, "results.jsonl", "earlier results\n")
	linked := mkdirT(t, filepath.Join(t.TempDir(), "linked"))
	target := filepath.Join(outside, "target.jsonl")
	writeT(t, outside, "target.jsonl", "a file elsewhere\n")
	if err := os.Symlink(target, filepath.Join(linked, "results.jsonl")); err != nil {
		t.Fatal(err)
	}
	// The name localhost resolves as each case says, and to this machine otherwise.
	local := func(string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}, nil }
	lookup := local
	prevLookup := evalLookupIP
	t.Cleanup(func() { evalLookupIP = prevLookup })
	evalLookupIP = func(host string) ([]net.IP, error) { return lookup(host) }
	elsewhere := func(*ReflectEval) {
		lookup = func(string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("192.0.2.7")}, nil
		}
	}
	unresolved := func(*ReflectEval) {
		lookup = func(string) ([]net.IP, error) { return nil, errors.New("no such host") }
	}
	ok := ReflectEval{Endpoint: "http://localhost:0", Model: "small", Context: 32768, Out: filepath.Join(t.TempDir(), "eval")}
	for _, c := range []struct {
		name    string
		change  func(*ReflectEval)
		wantErr string
	}{
		{"a host that is not on the machine", func(e *ReflectEval) { e.Endpoint = "http://example.com:8080" }, "not on this machine"},
		{"a host that names the machine in a longer name", func(e *ReflectEval) { e.Endpoint = "http://localhost.example.com" }, "not on this machine"},
		{"a localhost that resolves to another machine", elsewhere, "localhost resolves to 192.0.2.7"},
		{"a localhost that does not resolve", unresolved, "resolve localhost"},
		{"an endpoint that is no URL", func(e *ReflectEval) { e.Endpoint = "127.0.0.1:8080" }, "no URL"},
		{"no endpoint", func(e *ReflectEval) { e.Endpoint = "" }, "--endpoint"},
		{"no model", func(e *ReflectEval) { e.Model = "" }, "--model"},
		{"no out", func(e *ReflectEval) { e.Out = "" }, "--out"},
		{"a context of 8192", func(e *ReflectEval) { e.Context = 8192 }, "--context"},
		{"a negative count of sessions", func(e *ReflectEval) { e.Sessions = -1 }, "--sessions"},
		{"an out inside the folder of the store", func(e *ReflectEval) { e.Out = filepath.Join(dir, "eval") }, "folder of the store"},
		{"an out that is the folder of the store", func(e *ReflectEval) { e.Out = dir }, "folder of the store"},
		{"an out that is a symlink into the folder of the store", func(e *ReflectEval) { e.Out = filepath.Join(link, "eval") }, "folder of the store"},
		{"an out that holds results.jsonl", func(e *ReflectEval) { e.Out = full }, "results.jsonl"},
		{"an out that holds results.jsonl as a symlink", func(e *ReflectEval) { e.Out = linked }, "results.jsonl"},
	} {
		t.Run(c.name, func(t *testing.T) {
			lookup = local
			e := ok
			c.change(&e)
			var out bytes.Buffer
			err := RunReflectEval(e, &out)
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("err = %v, want one with %q", err, c.wantErr)
			}
			if out.Len() != 0 {
				t.Errorf("the check printed %q", out.String())
			}
		})
	}
	if _, err := os.Lstat(filepath.Join(dir, "eval")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused check made a folder in the folder of the store: %v", err)
	}
	if got := readT(t, filepath.Join(full, "results.jsonl")); got != "earlier results\n" {
		t.Errorf("the check replaced results.jsonl: %q", got)
	}
	if got := readT(t, target); got != "a file elsewhere\n" {
		t.Errorf("the check wrote through the symlink: %q", got)
	}

	t.Run("records that do not parse", func(t *testing.T) {
		lookup = local
		writeRecords(t, dir, nil, "no record")
		e := ok
		e.Out = filepath.Join(t.TempDir(), "eval")
		err := RunReflectEval(e, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "read the records of reflect") {
			t.Errorf("err = %v, want one with %q", err, "read the records of reflect")
		}
		// No file is left, so the next check can take the same folder.
		if _, err := os.Lstat(filepath.Join(e.Out, "results.jsonl")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a check that failed left results.jsonl: %v", err)
		}
	})

	t.Run("a store with no archive", func(t *testing.T) {
		empty := storeEnv(t)
		e := ok
		e.Out = filepath.Join(t.TempDir(), "eval")
		err := RunReflectEval(e, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "no archive of transcripts") {
			t.Errorf("err = %v, want one with %q", err, "no archive of transcripts")
		}
		if _, err := os.Lstat(empty); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a refused check made the folder of the store: %v", err)
		}
		if _, err := os.Lstat(e.Out); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a refused check made the folder of the results: %v", err)
		}
	})
}

// archiveLineCount returns the count of the lines of every transcript of the archive of the store in dir.
func archiveLineCount(t *testing.T, dir string) int {
	t.Helper()
	a, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	lasts, err := a.LastLines()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, l := range lasts {
		n += l.Lines
	}
	return n
}

func TestReflectEvalChangesNothing(t *testing.T) {
	newHome(t)
	dir := connectedStore(t)
	putTranscript(t, dir, "claude/p1/s-first.jsonl", claudeHeader("s-first"), personLines(passOld, "Add a retry.", "Never push without asking.", "Use small commits."))
	putTranscript(t, dir, "claude/p1/s-second.jsonl", claudeHeader("s-second"), personLines(passOld.Add(time.Hour), "Rename the flag."))
	writeStoreLog(t, dir, startEvent("s-first", passOld, ""), startEvent("s-second", passOld.Add(time.Hour), ""))
	writeRecords(t, dir, []reflectRecord{
		evalRecord("s-first", 3, reflectCorrection{Time: evalPush, Quote: "Never push without asking.", Summary: "Ask before a push.", Verdict: verdictCapture}),
		evalRecord("s-second", 1, reflectCorrection{Time: evalSecond, Quote: "Rename the flag.", Summary: "Name flags well.", Verdict: verdictCapture}),
	})
	if err := appendAnswersFile(filepath.Join(dir, storeAnswersFile), []reflectAnswer{
		{ID: correctionID("s-first", evalPush, "Never push without asking."), Session: "s-first", Time: evalPush, Reason: "No change.", Answered: "2026-11-21T10:00:00Z"},
	}, true); err != nil {
		t.Fatal(err)
	}
	files := []string{storeReflectFile, storeAnswersFile, storeLogFile}
	before := map[string]string{}
	for _, name := range files {
		before[name] = readT(t, filepath.Join(dir, name))
	}
	versions, lines := versionCount(t, dir), archiveLineCount(t, dir)
	var starts []string
	old := startStoreBackground
	startStoreBackground = func(dir string, args ...string) error {
		starts = append(starts, strings.Join(args, " "))
		return nil
	}
	t.Cleanup(func() { startStoreBackground = old })
	calls := evalAgent(t, noCorrections, nil)
	endpoint, out := evalTrap(t), filepath.Join(t.TempDir(), "eval")
	marker := markerGit(t)
	tmp := emptyTmp(t)

	if err := RunReflectEval(ReflectEval{Endpoint: endpoint, Model: "small", Context: 32768, Out: out}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 {
		t.Errorf("%d calls, want one extract for each record", len(*calls))
	}
	for _, name := range files {
		if got := readT(t, filepath.Join(dir, name)); got != before[name] {
			t.Errorf("%s changed", name)
		}
	}
	if got := versionCount(t, dir); got != versions {
		t.Errorf("the store holds %d versions, before %d", got, versions)
	}
	if got := archiveLineCount(t, dir); got != lines {
		t.Errorf("the archive holds %d lines, before %d", got, lines)
	}
	if len(starts) != 0 {
		t.Errorf("the check started in the background: %v", starts)
	}
	wantNoGit(t, marker, tmp)
}
