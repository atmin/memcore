package commands

import (
	"fmt"
	"strings"
)

// lineOp is one line of the change between two texts: kept, removed or added.
type lineOp struct {
	kind byte   // ' ' for a kept line, '-' for a removed line, '+' for an added line
	text string // the line, with its newline when it has one
}

// diffContext is the count of kept lines around each change in a unified diff.
const diffContext = 3

// splitLines splits a text into its lines, each with its newline. The last line has no newline when the text
// does not end with one.
func splitLines(s string) []string {
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// traceBudget is the most cells of saved rounds that lineChanges keeps, about 32 MB. Past it, lineChanges gives up
// the shortest list, and removes and adds the lines between the common start and end.
const traceBudget = 1 << 22

// lineChanges returns a list of kept, removed and added lines that turns a into b. It keeps the common start and
// end of the texts, and between them it finds the shortest list by the algorithm of Myers. Of a removed and an
// added line at one place, the removed line comes first. When the shortest list needs more memory than
// traceBudget, it removes and adds every line between the common start and end.
func lineChanges(a, b []string) []lineOp {
	start := 0
	for start < len(a) && start < len(b) && a[start] == b[start] {
		start++
	}
	end := 0
	for end < len(a)-start && end < len(b)-start && a[len(a)-1-end] == b[len(b)-1-end] {
		end++
	}
	ops := make([]lineOp, 0, len(a)+len(b)-start-end)
	for _, l := range a[:start] {
		ops = append(ops, lineOp{' ', l})
	}
	midA, midB := a[start:len(a)-end], b[start:len(b)-end]
	mid, ok := shortest(midA, midB)
	if !ok {
		mid = replaced(midA, midB)
	}
	ops = append(ops, mid...)
	for _, l := range a[len(a)-end:] {
		ops = append(ops, lineOp{' ', l})
	}
	return ops
}

// replaced returns the change that removes every line of a, then adds every line of b.
func replaced(a, b []string) []lineOp {
	ops := make([]lineOp, 0, len(a)+len(b))
	for _, l := range a {
		ops = append(ops, lineOp{'-', l})
	}
	for _, l := range b {
		ops = append(ops, lineOp{'+', l})
	}
	return ops
}

// shortest returns the shortest list of kept, removed and added lines that turns a into b, by the algorithm of
// Myers. It returns false when the saved rounds would pass traceBudget. An empty side needs no search.
func shortest(a, b []string) ([]lineOp, bool) {
	n, m := len(a), len(b)
	if n == 0 || m == 0 {
		return replaced(a, b), true
	}
	most := n + m
	off := most + 1
	v := make([]int, 2*most+3) // v[off+k]: the furthest x on the diagonal k
	var trace [][]int          // trace[d]: v[off-d-1 : off+d+2] before the round d
	cells := 0
	for d := 0; d <= most; d++ {
		if cells += 2*d + 3; cells > traceBudget {
			return nil, false
		}
		trace = append(trace, append([]int(nil), v[off-d-1:off+d+2]...))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				return backtrack(trace, a, b), true
			}
		}
	}
	return nil, false // not reached: the round n+m always ends
}

// backtrack walks the rounds of shortest back from the ends of a and b, and returns the lines in order. The
// saved round d holds the diagonals -d-1 to d+1.
func backtrack(trace [][]int, a, b []string) []lineOp {
	x, y := len(a), len(b)
	var ops []lineOp
	for d := len(trace) - 1; d >= 0; d-- {
		v := trace[d]
		at := func(k int) int { return v[k+d+1] }
		k := x - y
		prevK := k - 1
		if k == -d || (k != d && at(k-1) < at(k+1)) {
			prevK = k + 1
		}
		prevX := at(prevK)
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			ops = append(ops, lineOp{' ', a[x]})
		}
		if d == 0 {
			break
		}
		if x == prevX {
			ops = append(ops, lineOp{'+', b[prevY]})
		} else {
			ops = append(ops, lineOp{'-', a[prevX]})
		}
		x, y = prevX, prevY
	}
	for i, j := 0, len(ops)-1; i < j; i, j = i+1, j-1 {
		ops[i], ops[j] = ops[j], ops[i]
	}
	return ops
}

// countChanges returns the count of added lines and of removed lines.
func countChanges(ops []lineOp) (added, removed int) {
	for _, op := range ops {
		switch op.kind {
		case '+':
			added++
		case '-':
			removed++
		}
	}
	return added, removed
}

// unified returns the change from a to b in the unified format, with 3 kept lines around each change, or ""
// when the texts are equal.
func unified(oldName, newName string, a, b []string) string {
	ops := lineChanges(a, b)
	if added, removed := countChanges(ops); added+removed == 0 {
		return ""
	}
	// oldAt[i] and newAt[i] count the lines of a and of b before ops[i].
	oldAt, newAt := make([]int, len(ops)+1), make([]int, len(ops)+1)
	for i, op := range ops {
		oldAt[i+1], newAt[i+1] = oldAt[i], newAt[i]
		if op.kind != '+' {
			oldAt[i+1]++
		}
		if op.kind != '-' {
			newAt[i+1]++
		}
	}
	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", oldName, newName)
	for i := 0; i < len(ops); {
		for i < len(ops) && ops[i].kind == ' ' {
			i++
		}
		if i == len(ops) {
			break
		}
		start, last := max(i-diffContext, 0), i
		for j := i; j < len(ops) && j-last <= 2*diffContext+1; j++ {
			if ops[j].kind != ' ' {
				last = j
			}
		}
		end := min(last+diffContext+1, len(ops))
		fmt.Fprintf(&out, "@@ -%s +%s @@\n", hunkRange(oldAt[start], oldAt[end]), hunkRange(newAt[start], newAt[end]))
		for _, op := range ops[start:end] {
			out.WriteByte(op.kind)
			out.WriteString(op.text)
			if !strings.HasSuffix(op.text, "\n") {
				out.WriteString("\n\\ No newline at end of file\n")
			}
		}
		i = end
	}
	return out.String()
}

// hunkRange writes the lines from+1 to to of a hunk as the unified format does: the first line and the count, the
// first line alone for one line, and the line before the hunk for no line.
func hunkRange(from, to int) string {
	switch to - from {
	case 0:
		return fmt.Sprintf("%d,0", from)
	case 1:
		return fmt.Sprintf("%d", from+1)
	}
	return fmt.Sprintf("%d,%d", from+1, to-from)
}
