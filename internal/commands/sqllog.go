package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/atmin/memcore/internal/sqlstore"
)

// storeLogFile is the use log of the SQLite store, in the folder of the store. It holds one event for each line,
// in the form of the use log of the memory repo. It does not sync.
const storeLogFile = "log.jsonl"

// runStore runs a command of the SQLite store, then appends its event to the use log of the store, starts a sync,
// and starts the resident memcore by autoServe. The event holds no commit of git, and Run calls no keep for it: the store has no ref. Run appends nothing
// for sync and serve, for a quiet call, in a session of a reflect pass, and when the folder of the store does not exist after
// the command. A session of a reflect pass starts no sync either. A failed append or start warns, and keeps the
// result of the command. For a late call, Run returns no error and prints no warning.
func runStore(env Env, name string, args []string, run func(Env, []string) error) error {
	late := Late(name, args)
	e := &Event{Command: name}
	e.Agent, e.Session = agentSession()
	if !late {
		e.Level = storeLevel(env.Dir)
	}
	env.Event = e
	err := runSQL(env, name, args, run)
	if internal() {
		// A session of a reflect pass is memcore's own work, so it logs nothing and starts no background work.
		if late {
			return nil
		}
		return err
	}
	warnings := env.Err
	if late {
		warnings = io.Discard
	}
	if name != "sync" && name != "serve" && !(late && e.quiet) {
		e.Time = time.Now().UTC().Format(time.RFC3339)
		e.Outcome = "ok"
		if err != nil {
			e.Outcome, e.Error = "error", redact(err, e.inputs)
		}
		if dir, derr := storeDir(); derr == nil {
			if lerr := appendStoreEvent(dir, e); lerr != nil {
				fmt.Fprintf(warnings, "warning: %v\n", lerr)
			}
		}
	}
	if serr := autoSync(name, args); serr != nil {
		fmt.Fprintf(warnings, "warning: %v\n", serr)
	}
	autoServe(name, args, err)
	if late {
		return nil
	}
	return err
}

// storeLevel returns the level of the working directory dir as orient titles it, by levelOf, or "" outside home.
func storeLevel(dir string) string {
	h, err := home()
	if err != nil {
		return ""
	}
	level, err := levelOf(dir, h)
	if err != nil {
		return ""
	}
	return title(level)
}

// appendStoreEvent appends one event to the use log of the store in dir, as one line with one write, when the
// folder exists. The file has the mode 0600, also when it existed with a wider mode.
func appendStoreEvent(dir string, e *Event) error {
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find the store folder: %w", err)
	}
	if !info.IsDir() {
		return nil
	}
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode the event: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(dir, storeLogFile), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open the use log of the store: %w", err)
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return fmt.Errorf("make the use log of the store private: %w", err)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("append to the use log of the store: %w", err)
	}
	return nil
}

// readStoreLog reads the use log of the store in dir, as readLog reads the use log of the memory repo. It returns
// the events, and the count of the broken lines.
func readStoreLog(dir string) ([]Event, int, error) {
	return readLogFile(filepath.Join(dir, storeLogFile))
}

// versionPaths returns the paths of the versions vs, each once and sorted, for the event of a command.
func versionPaths(vs ...sqlstore.Version) []string {
	var out []string
	for _, v := range vs {
		if p, err := sqlstore.PathOf(v.Level, v.Kind, v.Name); err == nil {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// versionIDs returns the ids of the versions vs, in their order, for the field Made of an event.
func versionIDs(vs []sqlstore.Version) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.ID)
	}
	return out
}
