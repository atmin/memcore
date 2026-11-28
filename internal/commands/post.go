package commands

import (
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/store"
)

// participants is a flag that may repeat, and collects each name.
type participants []string

func (p *participants) String() string { return strings.Join(*p, ", ") }

func (p *participants) Set(name string) error {
	*p = append(*p, name)
	return nil
}

// checkParticipants refuses a name that store.ValidParticipant refuses.
func checkParticipants(names ...string) error {
	for _, name := range names {
		if !store.ValidParticipant(name) {
			return inputErrf("%q is no participant name: a participant name is lower case letters and digits, in groups joined by one hyphen, 32 characters at most", name)
		}
	}
	return nil
}

// checkNote refuses a document that is no note: a discussion is a note.
func checkNote(rel string) error {
	if store.Kind(rel) != "notes" || !strings.HasSuffix(rel, ".md") || store.IsTopicIndex(rel) {
		return inputErrf("%s is no note: a discussion is a note, and memcore draft note starts one", rel)
	}
	return nil
}

// runPost appends a post that it reads from standard input to a note, and commits it.
func runPost(env Env, args []string) error {
	const usage = "usage: memcore post <note> --as <participant> [--to <participant>] [--re <number>] < text"
	flags := flag.NewFlagSet("post", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	as := flags.String("as", "", "the participant who posts")
	var to participants
	flags.Var(&to, "to", "a participant whom the post addresses")
	re := flags.Int("re", 0, "the number of the post that this one answers")
	pos, err := parseInterleaved(flags, args)
	if err != nil {
		return usageErr(err.Error() + ": " + usage)
	}
	if len(pos) != 1 || *as == "" {
		return usageErr(usage)
	}
	reSet := false
	flags.Visit(func(f *flag.Flag) { reSet = reSet || f.Name == "re" })
	if reSet && *re < 1 {
		return inputErrf("--re names the number of a post, which is at least 1, not %d", *re)
	}
	if err := checkParticipants(append([]string{*as}, to...)...); err != nil {
		return err
	}
	repo, err := openRepo()
	if err != nil {
		return err
	}
	input, err := io.ReadAll(env.In)
	if err != nil {
		return fmt.Errorf("read standard input: %w", err)
	}
	text := strings.TrimSpace(string(input))
	if text == "" {
		return inputErrf("the text of the post is empty: pipe the text to standard input")
	}
	if found := store.Posts(text); len(found) > 0 {
		return inputErrf("line %d of the text is a post heading: memcore writes the heading of each post", found[0].Line+1)
	}
	unlock, err := lockWrite(repo)
	if err != nil {
		return err
	}
	defer unlock()
	t, err := store.OpenTree(repo)
	if err != nil {
		return err
	}
	rel, err := resolve(t, pos[0])
	if err != nil {
		return err
	}
	if err := checkNote(rel); err != nil {
		return err
	}
	env.event().Paths = []string{rel}
	full := filepath.Join(repo, filepath.FromSlash(rel))
	info, err := os.Stat(full)
	if err != nil {
		return fmt.Errorf("read %s: %w", rel, err)
	}
	old, err := os.ReadFile(full)
	if err != nil {
		return fmt.Errorf("read %s: %w", rel, err)
	}

	number := 1
	answered := false
	for _, p := range store.Posts(string(old)) {
		if p.Number == math.MaxInt {
			return inputErrf("%s holds post %d, the highest number that memcore can count, so it holds no more posts: start a new note", rel, p.Number)
		}
		number = max(number, p.Number+1)
		answered = answered || p.Number == *re
	}
	if *re > 0 && !answered {
		return inputErrf("%s holds no post %d, so --re %d answers no post", rel, *re, *re)
	}
	post := store.Post{Number: number, Author: *as, Time: time.Now().Format("2006-01-02 15:04"), To: to, Re: *re}
	content := []byte(strings.TrimRight(string(old), "\n") + "\n\n" + post.Heading() + "\n\n" + text + "\n")

	if found := guards.Secrets(string(content)); len(found) > 0 {
		for _, f := range found {
			fmt.Fprintf(env.Out, "%s:%d: %s\n", rel, f.Line, f.Message)
		}
		return inputErrf("the post holds a likely secret, so post wrote nothing: remove the secret, then post again")
	}
	report, err := guards.VerifyContent(repo, rel, content)
	if err != nil {
		return err
	}
	for _, f := range report.Faults {
		fmt.Fprintf(env.Out, "%s:%d: fault: %s\n", f.Path, f.Line, f.Message)
	}
	if len(report.Faults) > 0 {
		return inputErrf("%d faults, so post wrote nothing", len(report.Faults))
	}
	for _, f := range report.Warnings {
		fmt.Fprintf(env.Out, "%s:%d: warning: %s\n", f.Path, f.Line, f.Message)
	}

	msg, err := commitMessage(repo, rel, "post", fmt.Sprintf("post %d by %s", number, *as))
	if err != nil {
		return err
	}
	made, err := apply(repo, change{writes: []file{{path: rel, content: content, mode: info.Mode().Perm()}}, message: msg})
	if err != nil {
		return err
	}
	env.event().Made = []string{made}
	fmt.Fprintf(env.Out, "Posted %d to %s.\n", number, rel)
	return nil
}
