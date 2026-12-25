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
	"github.com/atmin/memcore/internal/sqlstore"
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

// noneFound is a judge that finds no memory for one correction.
func noneFound(thinking.Request) (string, error) {
	return `{"findings":[{"index":0,"kind":"none","reason":"None."}]}`, nil
}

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
		if err := RunReflectEval(ReflectEval{Endpoint: endpoint, Model: "small", Context: 32768, Out: out, Stage: "extract"}, &report); err != nil {
			t.Fatal(err)
		}
		in := 0
		for _, req := range *calls {
			in += (len(req.Prompt) + len(req.Input)) / 2
			if req.Endpoint != endpoint || req.Model != "small" {
				t.Errorf("request with the endpoint %q and the model %q", req.Endpoint, req.Model)
			}
		}
		want := "Model small at " + endpoint + ", with a context of 32768 tokens and extract parts of 73728 bytes.\n" +
			"\n" +
			"Extract: 2 records, 0 failed, 0 over the context.\n" +
			"  Recorded lines: 3. Found: 2 (67%). Missed: 1.\n" +
			"  With a document: 1 of 1 found (100%).\n" +
			"  Extra lines: 1.\n" +
			"  Quotes that match no line: 1.\n" +
			"  Lines of more than one record, each counted once: 0.\n" +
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
		e := ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: evalReserve + (len(header)+1+longest)/evalBytesPerToken + 1, Out: out, Stage: "extract"}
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
			if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: c.context, Out: out, Stage: "extract"}, &report); err != nil {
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
	if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: 32768, Out: filepath.Join(t.TempDir(), "eval"), Stage: "extract"}, &report); err != nil {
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
		{"a negative part", func(e *ReflectEval) { e.Part = -1 }, "--part"},
		{"a part over the limit of the context", func(e *ReflectEval) { e.Part = (32768-evalReserve)*evalBytesPerToken + 1 }, "--part"},
		{"an unknown stage", func(e *ReflectEval) { e.Stage = "both" }, "--stage"},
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

	t.Run("a store with no memory.db", func(t *testing.T) {
		// The folder holds an archive and records, and no database of the store.
		bare := storeEnv(t)
		putTranscript(t, bare, "claude/p1/s-first.jsonl", claudeHeader("s-first"), personLines(passOld, "Add a retry."))
		writeRecords(t, bare, []reflectRecord{evalRecord("s-first", 1)})
		for _, stage := range []string{"judge", ""} {
			e := ok
			e.Out, e.Stage = filepath.Join(t.TempDir(), "eval"), stage
			err := RunReflectEval(e, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), "holds no memory.db") {
				t.Errorf("stage %q: err = %v, want one with %q", stage, err, "holds no memory.db")
			}
			if _, err := os.Lstat(e.Out); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("stage %q: a refused check made the folder of the results: %v", stage, err)
			}
		}
		// The stage extract needs no memory, and makes no database.
		prev := thinking.Run
		defer func() { thinking.Run = prev }()
		thinking.Run = func(thinking.Request) (thinking.Reply, error) {
			return thinking.Reply{Output: []byte(`{"corrections":[]}`)}, nil
		}
		e := ok
		e.Out, e.Stage = filepath.Join(t.TempDir(), "eval"), "extract"
		if err := RunReflectEval(e, &bytes.Buffer{}); err != nil {
			t.Errorf("the stage extract: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(bare, storeDB)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the check made the database of the store: %v", err)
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
	calls := evalAgent(t, noCorrections, noneFound)
	endpoint, out := evalTrap(t), filepath.Join(t.TempDir(), "eval")
	marker := markerGit(t)
	tmp := emptyTmp(t)

	if err := RunReflectEval(ReflectEval{Endpoint: endpoint, Model: "small", Context: 32768, Out: out}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 4 {
		t.Errorf("%d calls, want one extract and one judge for each record", len(*calls))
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

// The recorded corrections of s-first in the judge tests: one with a memory, and two captures of one line.
var (
	evalPushC   = reflectCorrection{Time: evalPush, Quote: "Never push without asking.", Summary: "Ask before a push.", Verdict: verdictRetrieval, Path: passMemory}
	evalSmallC  = reflectCorrection{Time: evalSmall, Quote: "Use small commits.", Summary: "Commit small.", Verdict: verdictCapture}
	evalSmallC2 = reflectCorrection{Time: evalSmall, Quote: "small commits.", Summary: "Keep commits small.", Verdict: verdictCapture}
	evalBeforeC = reflectCorrection{Time: evalSecond, Quote: "Rename the flag.", Summary: "Name flags well.", Verdict: verdictBefore}
)

// heldNoneUnrelated judges three corrections: the memory of passFixture holds the first, none holds the second, and
// the third concerns no memory.
func heldNoneUnrelated(thinking.Request) (string, error) {
	return `{"findings":[{"index":0,"kind":"holds","path":"dev/memories/ask-before-push.md","reason":"The memory says so."},{"index":1,"kind":"none","reason":"No memory holds it."},{"index":2,"kind":"unrelated","reason":"Only this task."}]}`, nil
}

func TestReflectEvalJudge(t *testing.T) {
	failing := func(thinking.Request) (string, error) {
		return "", errors.New("call the local model: it answered 500 Internal Server Error")
	}
	for _, c := range []struct {
		name      string
		records   []reflectRecord
		judge     func(thinking.Request) (string, error)
		context   int
		wantCalls int
		has       []string
		hasNone   []string
		outcomes  string // of the groups, in order
	}{
		{"same and different verdicts",
			[]reflectRecord{evalRecord("s-first", 3, evalPushC, evalSmallC, evalSmallC2), evalRecord("s-second", 1, evalBeforeC)},
			heldNoneUnrelated, 32768, 1,
			[]string{"Judge: 1 group, 0 failed, 0 over the context.\n" +
				"  Records of the git store, with no judge: 0.\n" +
				"  Corrections judged: 3. Same verdict: 2 (67%).\n" +
				"  With a memory: 1 of 1 same (100%).\n" +
				"  The most frequent recorded verdict, capture: 2 of 3 (67%).\n" +
				"  capture as unrelated: 1\n" +
				"Calls: 1 in "},
			[]string{"Extract:", "Recorded lines"}, "ok"},
		// No correction is judged, so "With a memory" has a whole of 0, and the report names no most frequent verdict.
		{"a call that fails",
			[]reflectRecord{evalRecord("s-first", 3, evalPushC, evalSmallC)},
			failing, 32768, 1,
			[]string{"Judge: 1 group, 1 failed, 0 over the context.\n", "  Corrections judged: 0. Same verdict: 0.\n", "  With a memory: 0 of 0 same.\n"},
			[]string{"The most frequent recorded verdict"}, "failed"},
		// A context of 8192 + 200 tokens leaves 600 bytes for an input, and the summary alone takes more.
		{"an input over the context",
			[]reflectRecord{evalRecord("s-first", 3, reflectCorrection{Time: evalPush, Quote: "Never push without asking.", Summary: strings.Repeat("Ask before a push. ", 50), Verdict: verdictCapture})},
			failing, 8392, 0,
			[]string{"Judge: 1 group, 0 failed, 1 over the context.\n", "  Corrections judged: 0. Same verdict: 0.\n"},
			nil, "over the context"},
		{"a record with more lines than the archive holds",
			[]reflectRecord{evalRecord("s-first", 4, evalPushC)},
			failing, 32768, 0,
			[]string{"Judge: 1 group, 1 failed, 0 over the context.\n", "  Corrections judged: 0. Same verdict: 0.\n"},
			nil, "failed"},
		{"a key that left the archive",
			[]reflectRecord{evalRecord("s-gone", 1, evalPushC)},
			failing, 32768, 0,
			[]string{"Judge: 1 group, 1 failed, 0 over the context.\n", "  Corrections judged: 0. Same verdict: 0.\n"},
			nil, "failed"},
		{"a record with no correction and more lines than the archive holds",
			[]reflectRecord{evalRecord("s-first", 4)},
			failing, 32768, 0,
			[]string{"Judge: 1 group, 1 failed, 0 over the context.\n", "  Corrections judged: 0. Same verdict: 0.\n"},
			nil, "failed"},
		{"a recorded before gives no call",
			[]reflectRecord{evalRecord("s-second", 1, evalBeforeC)},
			failing, 32768, 0,
			[]string{"Judge: 0 groups, 0 failed, 0 over the context.\n", "  Corrections judged: 0. Same verdict: 0.\n"},
			nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, dir, _ := passFixture(t)
			writeRecords(t, dir, c.records)
			endpoint := evalTrap(t)
			calls := evalAgent(t, nil, c.judge)
			out := filepath.Join(t.TempDir(), "eval")
			var report bytes.Buffer
			if err := RunReflectEval(ReflectEval{Endpoint: endpoint, Model: "small", Context: c.context, Out: out, Stage: "judge"}, &report); err != nil {
				t.Fatal(err)
			}
			if len(*calls) != c.wantCalls {
				t.Errorf("%d calls, want %d", len(*calls), c.wantCalls)
			}
			for _, req := range *calls {
				if req.Endpoint != endpoint || req.Model != "small" {
					t.Errorf("request with the endpoint %q and the model %q", req.Endpoint, req.Model)
				}
			}
			wantReport(t, report.String(), c.has...)
			for _, l := range c.hasNone {
				if strings.Contains(report.String(), l) {
					t.Errorf("the report holds %q:\n%s", l, report.String())
				}
			}
			var outcomes []string
			results := evalResults(t, out)
			for _, r := range results {
				if r.Extract != nil {
					t.Errorf("the stage judge gave an extract: %+v", r.Extract)
				}
				for _, g := range r.Judge {
					outcomes = append(outcomes, g.Outcome)
				}
			}
			if got := strings.Join(outcomes, ","); got != c.outcomes {
				t.Errorf("outcomes = %q, want %q", got, c.outcomes)
			}
			if c.name != "same and different verdicts" {
				return
			}
			g := results[0].Judge[0]
			if g.Memories != 1 || len(g.Pairs) != 3 {
				t.Fatalf("group = %+v, want one memory and three pairs", g)
			}
			if p := g.Pairs[0]; p.Recorded != verdictRetrieval || p.Local != verdictRetrieval || p.Path != passMemory {
				t.Errorf("pair = %+v", p)
			}
			if p := g.Pairs[2]; p.Time != evalSmall || p.Quote != "small commits." || p.Recorded != verdictCapture || p.Local != verdictUnrelated || p.Reason != "Only this task." {
				t.Errorf("pair = %+v", p)
			}
			if len(results[1].Judge) != 0 {
				t.Errorf("the record of a correction from before = %+v, want no group", results[1].Judge)
			}
		})
	}
}

func TestReflectEvalJudgeFailsOnAClosedStore(t *testing.T) {
	_, dir, _ := passFixture(t)
	noAgent(t)
	events, _, err := readStoreLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := openStoreT(t, dir)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	c := evalCounts{recorded: map[string]int{}, pairs: map[string]int{}}
	e := ReflectEval{Endpoint: "http://127.0.0.1:0", Model: "small", Context: 32768}
	groups := evalJudgePart(e, s, evalRecord("s-first", 3, evalPushC, evalSmallC), nil, events, 1<<20, &c)
	if len(groups) != 1 || groups[0].Outcome != evalFailed || groups[0].Error == "" || len(groups[0].Pairs) != 0 {
		t.Errorf("groups = %+v, want one failed group with its error and no pair", groups)
	}
	if c.groups != 1 || c.judgeFailed != 1 || c.judged != 0 || c.same != 0 || c.memory != 0 {
		t.Errorf("counts = %+v, want one failed group and no judged correction", c)
	}
}

// checkJudgePaths checks that the judge of req got the memories of the paths want, in that order.
func checkJudgePaths(t *testing.T, req thinking.Request, want []string) {
	t.Helper()
	var in struct{ Memories []thinking.Memory }
	if err := json.Unmarshal([]byte(req.Input), &in); err != nil {
		t.Fatal(err)
	}
	if in.Memories == nil {
		t.Fatal("the judge must receive a JSON array of memories")
	}
	var paths []string
	for _, m := range in.Memories {
		paths = append(paths, m.Path)
	}
	if !slices.Equal(paths, want) {
		t.Errorf("judge got %v, want %v", paths, want)
	}
}

func TestReflectEvalGivesTheJudgeTheMemoriesOfTheTime(t *testing.T) {
	t.Run("a later version and a later memory stay out", func(t *testing.T) {
		_, dir, v := passFixture(t)
		// The memory changes, and a new one appears, after the corrections of s-first.
		putVersion(t, dir, v.Doc, &v, passMemory, memoryAt("Read before you push: ask the person first.", "Push only after a yes."), passOld.Add(30*time.Minute))
		putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/memories/later.md", memoryAt("Read later.", "Later."), passOld.Add(30*time.Minute))
		writeRecords(t, dir, []reflectRecord{evalRecord("s-first", 3, evalPushC, evalSmallC)})
		calls := evalAgent(t, nil, func(thinking.Request) (string, error) {
			return `{"findings":[{"index":0,"kind":"none","reason":"None."},{"index":1,"kind":"none","reason":"None."}]}`, nil
		})
		if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: 32768, Out: filepath.Join(t.TempDir(), "eval"), Stage: "judge"}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if len(*calls) != 1 {
			t.Fatalf("%d calls of the judge, want 1", len(*calls))
		}
		in := (*calls)[0].Input
		if !strings.Contains(in, "Push only when the person asks.") || strings.Contains(in, "Push only after a yes.") || strings.Contains(in, "dev/memories/later.md") {
			t.Errorf("the judge does not get the memories at the time of the corrections:\n%s", in)
		}
	})

	// The level holds eight memories. Five match "push". The session reads a sixth at its last correction, and a
	// seventh after it. The eighth alone is over the context of the check.
	t.Run("the nearest memories and the read ones", func(t *testing.T) {
		_, dir, _ := passFixture(t)
		for _, name := range []string{"push-a", "push-b", "push-c", "push-d", "frost", "later", "long"} {
			body := "Snow."
			if strings.HasPrefix(name, "push-") {
				body = "Push."
			}
			if name == "long" {
				body = strings.Repeat("Snow. ", 1000)
			}
			putVersion(t, dir, sqlstore.NewDocID(), nil, "dev/memories/"+name+".md", memoryAt("Weather.", body), passOld.Add(-time.Hour))
		}
		writeStoreLog(t, dir, startEvent("s-first", passOld, ""),
			Event{Session: "s-first", Time: evalSmall, Command: "show", Outcome: "ok", Paths: []string{"dev/memories/frost.md"}},
			Event{Session: "s-first", Time: passOld.Add(2*time.Minute + time.Second).Format(time.RFC3339), Command: "show", Outcome: "ok", Paths: []string{"dev/memories/later.md"}})
		// The latest correction comes first in the record.
		writeRecords(t, dir, []reflectRecord{evalRecord("s-first", 3,
			reflectCorrection{Time: evalSmall, Quote: "Use small commits.", Summary: "Commit small.", Verdict: verdictCapture},
			reflectCorrection{Time: evalPush, Quote: "Never push without asking.", Summary: "Ask before a push.", Verdict: verdictCapture})})
		calls := evalAgent(t, nil, func(req thinking.Request) (string, error) {
			checkJudgePaths(t, req, nearestPaths)
			return `{"findings":[{"index":0,"kind":"none","reason":"Absent."},{"index":1,"kind":"none","reason":"Absent."}]}`, nil
		})
		// The available 3,000 bytes fit the chosen memories. The long memory alone takes 6,000 bytes.
		out := filepath.Join(t.TempDir(), "eval")
		var report bytes.Buffer
		if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: evalReserve + 1000, Out: out, Stage: "judge"}, &report); err != nil {
			t.Fatal(err)
		}
		if len(*calls) != 1 || !strings.Contains(report.String(), "Judge: 1 group, 0 failed, 0 over the context.") {
			t.Errorf("judge made %d calls:\n%s", len(*calls), report.String())
		}
		if g := evalResults(t, out)[0].Judge; len(g) != 1 || g[0].Memories != len(nearestPaths) {
			t.Errorf("groups = %+v, want one with %d memories", g, len(nearestPaths))
		}
	})
}

func TestReflectEvalJudgesNoRecordOfTheGitStore(t *testing.T) {
	_, dir, _ := passFixture(t)
	old := evalRecord("s-first", 0, evalPushC, evalSmallC)
	old.Blob = "0123456789abcdef0123456789abcdef01234567"
	writeRecords(t, dir, []reflectRecord{old})
	noAgent(t)
	out := filepath.Join(t.TempDir(), "eval")
	var report bytes.Buffer
	if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: 32768, Out: out, Stage: "judge"}, &report); err != nil {
		t.Fatal(err)
	}
	wantReport(t, report.String(), "Judge: 0 groups, 0 failed, 0 over the context.\n  Records of the git store, with no judge: 1.\n  Corrections judged: 0. Same verdict: 0.\n")
	if r := evalResults(t, out); len(r) != 1 || len(r[0].Judge) != 0 {
		t.Errorf("results = %+v, want one record with no group", r)
	}
}

func TestReflectEvalStage(t *testing.T) {
	extract := func(thinking.Request) (string, error) {
		return fmt.Sprintf(`{"corrections":[{"time":%q,"quote":"Never push without asking.","summary":"Ask first."}]}`, evalPush), nil
	}
	judges := func(calls []thinking.Request) (n int) {
		for _, req := range calls {
			if strings.Contains(req.Schema, `"findings"`) {
				n++
			}
		}
		return n
	}
	for _, c := range []struct {
		stage    string
		extracts int
		judges   int
		has      []string
		hasNone  []string
	}{
		{"extract", 1, 0, []string{"Extract: 1 record, 0 failed, 0 over the context.\n", "Calls: 1 in"}, []string{"Judge:", "Records of the git store", "With a memory", "The most frequent recorded verdict"}},
		{"judge", 0, 1, []string{"Judge: 1 group, 0 failed, 0 over the context.\n", "Calls: 1 in"}, []string{"Extract:", "extract parts", "Recorded lines", "With a document", "Extra lines", "Quotes that match no line"}},
	} {
		t.Run(c.stage, func(t *testing.T) {
			_, dir, _ := passFixture(t)
			writeRecords(t, dir, []reflectRecord{evalRecord("s-first", 3, evalPushC, evalSmallC, evalSmallC2)})
			calls := evalAgent(t, extract, heldNoneUnrelated)
			out := filepath.Join(t.TempDir(), "eval")
			var report bytes.Buffer
			if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: 32768, Out: out, Stage: c.stage}, &report); err != nil {
				t.Fatal(err)
			}
			if j := judges(*calls); j != c.judges || len(*calls)-j != c.extracts {
				t.Errorf("%d calls of extract and %d of the judge, want %d and %d", len(*calls)-j, j, c.extracts, c.judges)
			}
			wantReport(t, report.String(), c.has...)
			for _, l := range c.hasNone {
				if strings.Contains(report.String(), l) {
					t.Errorf("the report holds %q:\n%s", l, report.String())
				}
			}
			if r := evalResults(t, out)[0]; (r.Extract != nil) != (c.extracts > 0) || (len(r.Judge) > 0) != (c.judges > 0) {
				t.Errorf("result = %+v", r)
			}
		})
	}

	t.Run("no stage gives both parts", func(t *testing.T) {
		_, dir, _ := passFixture(t)
		writeRecords(t, dir, []reflectRecord{evalRecord("s-first", 3, evalPushC, evalSmallC, evalSmallC2), evalRecord("s-second", 1, evalBeforeC)})
		endpoint := evalTrap(t)
		evalClock(t)
		calls := evalAgent(t, func(req thinking.Request) (string, error) {
			if strings.Contains(req.Input, `"session":"s-first"`) {
				return extract(req)
			}
			return `{"corrections":[]}`, nil
		}, heldNoneUnrelated)
		var report bytes.Buffer
		if err := RunReflectEval(ReflectEval{Endpoint: endpoint, Model: "small", Context: 32768, Out: filepath.Join(t.TempDir(), "eval")}, &report); err != nil {
			t.Fatal(err)
		}
		in := 0
		for _, req := range *calls {
			in += (len(req.Prompt) + len(req.Input)) / 2
		}
		want := "Model small at " + endpoint + ", with a context of 32768 tokens and extract parts of 73728 bytes.\n" +
			"\n" +
			"Extract: 2 records, 0 failed, 0 over the context.\n" +
			"  Recorded lines: 3. Found: 1 (33%). Missed: 2.\n" +
			"  With a document: 0 of 0 found.\n" +
			"  Extra lines: 0.\n" +
			"  Quotes that match no line: 0.\n" +
			"  Lines of more than one record, each counted once: 0.\n" +
			"Judge: 1 group, 0 failed, 0 over the context.\n" +
			"  Records of the git store, with no judge: 0.\n" +
			"  Corrections judged: 3. Same verdict: 2 (67%).\n" +
			"  With a memory: 1 of 1 same (100%).\n" +
			"  The most frequent recorded verdict, capture: 2 of 3 (67%).\n" +
			"  capture as unrelated: 1\n" +
			fmt.Sprintf("Calls: 3 in 1m30s. Tokens: %d in, 30 out, at 2.0 bytes for a token.\n", in)
		if report.String() != want {
			t.Errorf("report:\n%s\nwant:\n%s", report.String(), want)
		}
	})

	t.Run("no stage and a record that the archive no longer matches give no call", func(t *testing.T) {
		_, dir, _ := passFixture(t)
		writeRecords(t, dir, []reflectRecord{evalRecord("s-first", 4, evalPushC)})
		calls := evalAgent(t, nil, nil)
		out := filepath.Join(t.TempDir(), "eval")
		var report bytes.Buffer
		if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: 32768, Out: out}, &report); err != nil {
			t.Fatal(err)
		}
		if len(*calls) != 0 {
			t.Errorf("%d calls, want none", len(*calls))
		}
		wantReport(t, report.String(), "Extract: 1 record, 1 failed, 0 over the context.\n", "Judge: 1 group, 1 failed, 0 over the context.\n")
		r := evalResults(t, out)[0]
		want := "the record read 4 lines of claude/p1/s-first.jsonl, and the archive holds 3"
		if r.Extract == nil || r.Extract.Error != want || len(r.Judge) != 1 || r.Judge[0].Error != want {
			t.Errorf("result = %+v, want the error %q in both parts", r, want)
		}
	})

	t.Run("another value is an error", func(t *testing.T) {
		_, dir, _ := passFixture(t)
		writeRecords(t, dir, []reflectRecord{evalRecord("s-first", 3, evalPushC)})
		noAgent(t)
		err := RunReflectEval(ReflectEval{Endpoint: "http://127.0.0.1:0", Model: "small", Context: 32768, Out: filepath.Join(t.TempDir(), "eval"), Stage: "measure"}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "--stage") {
			t.Errorf("err = %v, want one with %q", err, "--stage")
		}
	})
}

func TestReflectEvalPart(t *testing.T) {
	// Six short lines of the person, then one line of about 1,500 bytes, then two short ones.
	var texts []string
	for i := 0; i < 6; i++ {
		texts = append(texts, fmt.Sprintf("Line %d. %s", i, strings.Repeat("Keep it short. ", 12)))
	}
	texts = append(texts, strings.Repeat("One long line. ", 100), "Then a short one.", "And a last one.")
	limit := (32768 - evalReserve) * evalBytesPerToken
	for _, c := range []struct {
		name   string
		part   int
		report string // the part of the first line of the report
		calls  int    // 0 for more than one
	}{
		{"a part size", 600, "with a context of 32768 tokens and extract parts of 600 bytes.\n", 0},
		{"no part size", 0, fmt.Sprintf("with a context of 32768 tokens and extract parts of %d bytes.\n", limit), 1},
		{"the limit of the context", limit, fmt.Sprintf("with a context of 32768 tokens and extract parts of %d bytes.\n", limit), 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, dir, _ := passFixture(t)
			putTranscript(t, dir, "claude/p1/s-parts.jsonl", claudeHeader("s-parts"), personLines(passOld, texts...))
			writeRecords(t, dir, []reflectRecord{evalRecord("s-parts", len(texts))})
			calls := evalAgent(t, noCorrections, nil)
			out := filepath.Join(t.TempDir(), "eval")
			var report bytes.Buffer
			if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: 32768, Out: out, Stage: "extract", Part: c.part}, &report); err != nil {
				t.Fatal(err)
			}
			wantReport(t, report.String(), c.report, "Extract: 1 record, 0 failed, 0 over the context.\n")
			if x := evalResults(t, out)[0].Extract; x == nil || x.Outcome != evalOK {
				t.Errorf("extract = %+v, want the outcome ok", x)
			}
			if c.calls == 1 && len(*calls) != 1 || c.calls == 0 && len(*calls) < 3 {
				t.Fatalf("%d calls, want %d, or at least 3 for 0", len(*calls), c.calls)
			}
			seen, long := 0, 0
			for _, req := range *calls {
				// An input holds the header, and then its lines.
				lines := strings.Count(strings.TrimSuffix(req.Input, "\n"), "\n")
				seen += lines
				if c.part == 0 || len(req.Input) <= c.part {
					continue
				}
				long++
				if lines != 1 || !strings.Contains(req.Input, "One long line.") {
					t.Errorf("an input of %d bytes and %d lines is over the part of %d bytes", len(req.Input), lines, c.part)
				}
			}
			if seen != len(texts) {
				t.Errorf("the inputs hold %d lines, want %d", seen, len(texts))
			}
			if c.calls == 0 && long != 1 {
				t.Errorf("%d inputs over the part, want 1: the long line", long)
			}
		})
	}
}

// Transcripts of one family share lines: a session that a person forks or resumes starts with the lines of the first.
// The report counts such a line once, whichever record names it. The results keep the view of each record.
func TestReflectEvalCountsASharedLineOnce(t *testing.T) {
	_, dir, _ := passFixture(t)
	at := passOld.Add(5 * time.Hour)
	shared := []string{"Add a cache.", "Never force push.", "Keep it short."}
	putTranscript(t, dir, "claude/p1/s-a.jsonl", claudeHeader("s-a"), personLines(at, shared...))
	putTranscript(t, dir, "claude/p1/s-b.jsonl", claudeHeader("s-b"), personLines(at, append(shared, "Use tabs.")...))
	// Another session holds another line at the time of "Never force push.". It is no shared line.
	putTranscript(t, dir, "claude/p1/s-c.jsonl", claudeHeader("s-c"), personLines(at.Add(time.Minute), "Something else."))
	force, short, tabs := at.Add(time.Minute).Format(time.RFC3339), at.Add(2*time.Minute).Format(time.RFC3339), at.Add(3*time.Minute).Format(time.RFC3339)
	forceC := reflectCorrection{Time: force, Quote: "Never force push.", Summary: "Ask before a force push.", Verdict: verdictCapture}
	writeRecords(t, dir, []reflectRecord{
		// The first pass recorded the shared line in s-a, and not in s-b.
		evalRecord("s-a", 3, forceC),
		evalRecord("s-b", 4, reflectCorrection{Time: tabs, Quote: "Use tabs.", Summary: "Indent with tabs.", Verdict: verdictCapture}),
		evalRecord("s-c", 1, reflectCorrection{Time: force, Quote: "Something else.", Summary: "Else.", Verdict: verdictCapture}),
	})
	// The person documented the shared line from s-a.
	if err := appendAnswersFile(filepath.Join(dir, storeAnswersFile), []reflectAnswer{
		{ID: correctionID("s-a", force, "Never force push."), Session: "s-a", Time: force, Path: passMemory, Answered: reflectNow.Format(time.RFC3339)},
	}, false); err != nil {
		t.Fatal(err)
	}
	// The local model finds the shared line in s-b only, with one more line.
	evalAgent(t, func(req thinking.Request) (string, error) {
		if strings.Contains(req.Input, `"session":"s-b"`) {
			return fmt.Sprintf(`{"corrections":[{"time":%q,"quote":"Never force push.","summary":"Ask first."},{"time":%q,"quote":"Keep it short.","summary":"Be brief."}]}`, force, short), nil
		}
		return `{"corrections":[]}`, nil
	}, nil)
	out := filepath.Join(t.TempDir(), "eval")
	var report bytes.Buffer
	if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: 32768, Out: out, Stage: "extract"}, &report); err != nil {
		t.Fatal(err)
	}
	wantReport(t, report.String(), "Extract: 3 records, 0 failed, 0 over the context.\n"+
		"  Recorded lines: 3. Found: 1 (33%). Missed: 2.\n"+
		"  With a document: 1 of 1 found (100%).\n"+
		"  Extra lines: 1.\n"+
		"  Quotes that match no line: 0.\n"+
		"  Lines of more than one record, each counted once: 1.\n")
	// Each record keeps its own view: s-a missed the line, and s-b returned it as an extra line.
	results := evalResults(t, out)
	if a, b, c := results[0].Extract, results[1].Extract, results[2].Extract; len(a.Missed) != 1 || len(a.Found) != 0 ||
		len(b.Extra) != 2 || len(b.Missed) != 1 || len(b.Found) != 0 || len(c.Missed) != 1 {
		t.Errorf("results = %+v, %+v, %+v", a, b, c)
	}
}

// Two lines are one line only when the pass can prove it: the same turn after the same events, as turnSources
// proves a copied turn. A line that merely has the time and the text of another stays apart.
func TestReflectEvalKeepsUnprovenLinesApart(t *testing.T) {
	at := passOld.Add(5 * time.Hour)
	force := at.Add(time.Minute).Format(time.RFC3339)
	you := func(when, text string) archive.Line { return archive.Line{Time: when, Who: "you", Text: text} }
	for _, c := range []struct {
		name          string
		first, second []archive.Line
		quote         string // what the local model returns for the second transcript, at the time of the recorded line
	}{
		{"an equal line after other events",
			personLines(at, "Add a cache.", "Never force push."),
			personLines(at, "Add a queue.", "Never force push."), "Never force push."},
		{"another line of the same time",
			[]archive.Line{you(at.Format(time.RFC3339), "Add a cache."), you(force, "Never force push."), you(force, "Keep it short.")},
			[]archive.Line{you(at.Format(time.RFC3339), "Add a cache."), you(force, "Never force push."), you(force, "Keep it short.")}, "Keep it short."},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, dir, _ := passFixture(t)
			putTranscript(t, dir, "claude/p1/s-a.jsonl", claudeHeader("s-a"), c.first)
			putTranscript(t, dir, "claude/p1/s-b.jsonl", claudeHeader("s-b"), c.second)
			writeRecords(t, dir, []reflectRecord{
				evalRecord("s-a", len(c.first), reflectCorrection{Time: force, Quote: "Never force push.", Summary: "Ask before a force push.", Verdict: verdictCapture}),
				evalRecord("s-b", len(c.second)),
			})
			evalAgent(t, func(req thinking.Request) (string, error) {
				if strings.Contains(req.Input, `"session":"s-b"`) {
					return fmt.Sprintf(`{"corrections":[{"time":%q,"quote":%q,"summary":"A summary."}]}`, force, c.quote), nil
				}
				return `{"corrections":[]}`, nil
			}, nil)
			var report bytes.Buffer
			if err := RunReflectEval(ReflectEval{Endpoint: evalTrap(t), Model: "small", Context: 32768, Out: filepath.Join(t.TempDir(), "eval"), Stage: "extract"}, &report); err != nil {
				t.Fatal(err)
			}
			wantReport(t, report.String(), "  Recorded lines: 1. Found: 0 (0%). Missed: 1.\n", "  Extra lines: 1.\n",
				"  Lines of more than one record, each counted once: 0.\n")
		})
	}
}
