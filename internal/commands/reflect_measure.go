package commands

import (
	"strings"
	"unicode"

	"github.com/atmin/memcore/internal/thinking"
)

// stageMeasure is the stage of the check that calls no model. It measures, against the records of the reflect
// passes, how much code could take over from the model of a pass.
const stageMeasure = "measure"

// transcriptLine is one line of a trimmed transcript after its header.
type transcriptLine struct {
	Time string `json:"time"`
	Who  string `json:"who"`
	Text string `json:"text"`
}

// isYou reports whether a line is a line of the person. A line with no text is none, as thinking.Extract reads it.
func isYou(l transcriptLine) bool {
	return l.Who == "you" && l.Text != ""
}

// measureRule is a pure function of the lines of one transcript and the index of one line of the person. A drop
// rule says that the line holds no correction. A flag rule says that the line likely holds one, and drops nothing.
type measureRule struct {
	name string
	drop bool
	hits func(lines []transcriptLine, i int) bool
}

// longBytes is the size of the text over which the rule long drops a line. extraLong holds the other sizes that the
// report counts, outside the drop rules together.
const longBytes = 2000

var extraLong = []int{1000, 4000}

// measureRules are the rules of the stage, the drop rules first.
var measureRules = []measureRule{
	{"first", true, ruleFirst},
	{"reply", true, ruleReply},
	{"long", true, longer(longBytes)},
	{"approval", true, ruleApproval},
	{"harness", true, ruleHarness},
	{"after-rejected", false, ruleAfterRejected},
	{"mark", false, ruleMark},
	{"negation", false, ruleNegation},
}

// ruleFirst hits the first line of the person of a transcript.
func ruleFirst(lines []transcriptLine, i int) bool {
	for _, l := range lines[:i] {
		if isYou(l) {
			return false
		}
	}
	return true
}

// ruleReply hits a line that answers a question: the last agent line before it ends with a question mark, and no
// other line of the person comes between them.
func ruleReply(lines []transcriptLine, i int) bool {
	for j := i - 1; j >= 0; j-- {
		switch {
		case isYou(lines[j]):
			return false
		case lines[j].Who == "agent":
			return strings.HasSuffix(strings.TrimSpace(lines[j].Text), "?")
		}
	}
	return false
}

// longer returns a rule that hits a line whose text is over n bytes.
func longer(n int) func([]transcriptLine, int) bool {
	return func(lines []transcriptLine, i int) bool {
		return len(lines[i].Text) > n
	}
}

// approvals are the texts of the rule approval, in lower case and without a final full stop or exclamation mark.
var approvals = setOf("yes", "y", "ok", "okay", "go", "go ahead", "continue", "proceed", "do it", "lgtm", "thanks",
	"thank you", "sure", "great", "perfect", "yes please", "sounds good")

// ruleApproval hits a line that only approves.
func ruleApproval(lines []transcriptLine, i int) bool {
	text := strings.ToLower(strings.TrimSpace(lines[i].Text))
	if strings.HasSuffix(text, ".") || strings.HasSuffix(text, "!") {
		text = text[:len(text)-1]
	}
	return approvals[text]
}

// ruleHarness hits a line that the harness of the agent wrote, such as a command or a tag.
func ruleHarness(lines []transcriptLine, i int) bool {
	text := strings.TrimSpace(lines[i].Text)
	return strings.HasPrefix(text, "/") || strings.HasPrefix(text, "<")
}

// ruleAfterRejected hits a line that comes right after a rejected call.
func ruleAfterRejected(lines []transcriptLine, i int) bool {
	return i > 0 && lines[i-1].Who == "rejected"
}

// ruleMark hits a line that holds a mark.
func ruleMark(lines []transcriptLine, i int) bool {
	for _, m := range []string{"#wrong", "#again", "#stale"} {
		if strings.Contains(lines[i].Text, m) {
			return true
		}
	}
	return false
}

// negations are the words of the rule negation.
var negations = setOf("no", "not", "don't", "dont", "never", "instead", "wrong", "shouldn't", "why", "again", "stop",
	"actually", "but", "rather", "prefer", "always")

// ruleNegation hits a line that holds one of negations as a whole word, in any case.
func ruleNegation(lines []transcriptLine, i int) bool {
	text := strings.ReplaceAll(strings.ToLower(lines[i].Text), "’", "'")
	words := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\'' })
	for _, w := range words {
		if negations[strings.Trim(w, "'")] {
			return true
		}
	}
	return false
}

// setOf returns a set of words.
func setOf(words ...string) map[string]bool {
	set := map[string]bool{}
	for _, w := range words {
		set[w] = true
	}
	return set
}

// excerptCuts are the sizes, in bytes, to which an excerpt cuts its agent line.
var excerptCuts = []int{1000, 2000, 4000}

// excerptCalls is the most calls that an excerpt keeps.
const excerptCalls = 5

// measureTops are the ranks that the report counts a recorded memory within.
var measureTops = []int{1, 3, 5, 10}

// measureQueries names the two queries of a correction.
var measureQueries = []string{"the quote", "the quote and the summary"}

// measureResult is one line of results.jsonl in the measure stage: what the stage found for one record. It holds no
// text of the transcript besides the recorded quotes.
type measureResult struct {
	Session   string         `json:"session"`
	File      string         `json:"file"`
	Error     string         `json:"error,omitempty"`
	Bytes     int            `json:"bytes"` // the size of the transcript
	Lines     []measureLine  `json:"lines,omitempty"`
	Unmatched []measureQuote `json:"unmatched,omitempty"`
	Ranked    []measureRank  `json:"ranked,omitempty"`
}

// measureLine is one line of the person: its time, the size of its text, the rules that hit it, and the count of
// its recorded corrections. A line that the rule harness hits also has its start, from harnessStart.
type measureLine struct {
	Time        string   `json:"time"`
	Bytes       int      `json:"bytes"`
	Rules       []string `json:"rules,omitempty"`
	Start       string   `json:"start,omitempty"`
	Corrections int      `json:"corrections,omitempty"`
}

// startBytes is the most bytes of a name in a start.
const startBytes = 40

// startCount counts the lines of one start: the hits, the hits with a recorded correction, and the size of their
// text.
type startCount struct {
	hits, with, bytes int
}

// startRow is one start with its counts.
type startRow struct {
	name string
	startCount
}

// measureStartRows is the most starts that the report prints.
const measureStartRows = 30

// measureQuote is a recorded correction whose time matches no line of the person.
type measureQuote struct {
	Time  string `json:"time"`
	Quote string `json:"quote"`
}

// measureRank is one recorded correction that names a memory, with the rank of that memory for each query. A rank
// of 0 means that the stage skipped the correction, for the reason in Skipped.
type measureRank struct {
	Time            string `json:"time"`
	Quote           string `json:"quote"`
	Verdict         string `json:"verdict"`
	Path            string `json:"path"`
	Memories        int    `json:"memories,omitempty"` // the count of memories on the path of the level
	Rank            int    `json:"rank,omitempty"`     // by the quote
	RankWithSummary int    `json:"rank_with_summary,omitempty"`
	Skipped         string `json:"skipped,omitempty"`
}

// measureCounts are the totals of the report of the measure stage.
type measureCounts struct {
	records, failed                               int
	lines, withCorrection, corrections, unmatched int
	short, shortCorrections                       int
	hits, hitsWith                                map[string]int // by rule
	replyNegation, replyNegationWith              int            // the hits of reply that negation also hits, and those with a recorded correction
	starts                                        map[string]startCount
	kept, keptCorrections                         int
	transcriptBytes                               int
	excerptAll, excerptKept                       map[int]int // by cut
	named, noCommit, notAmong, loadFailed, ranked int
	tops                                          [2][4]int         // by query, then by top
	groups                                        map[[2]string]int // the size of the memories of each group, by record and seen commit
	memories                                      int               // the count of the memories of all groups
	selection                                     selectionTotals
	topBytes                                      [2]int // the size of the top 5 of all ranked corrections, by query
}

// selectionTotals compares all memories on the path with the memories chosen for each judge call.
type selectionTotals struct {
	groups, failed        int
	all, chosen           int
	allBytes, chosenBytes int
}

// memoryLoad is the memories of one seen commit and one level, or the error of their read.
type memoryLoad struct {
	memories []thinking.Memory
	err      error
}

type memoryLoads map[[2]string]memoryLoad
