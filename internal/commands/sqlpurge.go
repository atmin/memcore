package commands

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
)

// runSQLPurge removes the body of an explicit version after the person confirms. It lists every version
// that names the body before it asks, and keeps those version rows after the purge.
func runSQLPurge(env Env, args []string) error {
	if err := guards.Agent(); err != nil {
		return err
	}
	const usage = "usage: memcore purge <path>@<version> | doc:<id>@<version>, with " + storeSwitch + "=sqlite"
	if len(args) != 1 {
		return usageErr(usage)
	}
	a, err := parseDocArg(args[0])
	if err != nil {
		return err
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	if a, err = resolveArg(s, a); err != nil {
		return err
	}
	if a.version == "" {
		return usageErr(usage)
	}
	doc, err := findDoc(s, a)
	if err != nil {
		return err
	}
	v, err := findVersion(s, doc, a.version)
	if err != nil {
		return err
	}
	if v.Forgotten {
		return inputErrf("the version %s is forgotten and has no body to purge", v.ID)
	}
	if _, err := s.Body(v.Body); err != nil && !errors.Is(err, sqlstore.ErrNotFound) {
		return fmt.Errorf("read the body of the version %s before its purge: %w", v.ID, err)
	}
	versions, err := s.VersionsOfBody(v.Body)
	if err != nil {
		return err
	}
	var preview strings.Builder
	fmt.Fprintln(&preview, "These versions name the body:")
	for _, version := range versions {
		fmt.Fprintf(&preview, "  %s@%s (doc:%s@%s), for the reason %q\n",
			versionPath(version), version.ID, version.Doc, version.ID, version.Reason)
	}
	fmt.Fprintln(&preview, "Purge leaves copies in transcripts, backups of the store folder, and the old git repo.")
	if _, err := io.WriteString(env.Out, preview.String()); err != nil {
		return fmt.Errorf("print the versions before the purge: %w", err)
	}
	confirm := env.Confirm
	if confirm == nil {
		confirm = guards.Confirm
	}
	ok, err := confirm("Purge this body for good? [y/N] ")
	if err != nil {
		return fmt.Errorf("confirm the purge: %w", err)
	}
	if !ok {
		_, err := fmt.Fprintln(env.Out, "Nothing purged.")
		return err
	}
	if err := s.Purge(v.Body, time.Now().UnixNano()); err != nil {
		return err
	}
	_, err = fmt.Fprintf(env.Out, "Purged the body %s. The version rows stay.\n", v.Body)
	return err
}
