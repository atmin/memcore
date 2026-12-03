package commands

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/atmin/memcore/internal/guards"
	"github.com/atmin/memcore/internal/sqlstore"
)

// runSQLAccept accepts the versions that its arguments name, in one transaction. Each argument is a version id, or
// its first characters as review prints them. Only the person runs it: it calls guards.Agent before it opens the
// store. It accepts nothing when it refuses one version: an unknown one, one that fits two or more versions, or
// one of a kind that needs no accept. Then it brings the folder files and the links up to date.
func runSQLAccept(env Env, args []string) error {
	if err := guards.Agent(); err != nil {
		return err
	}
	if len(args) == 0 {
		return usageErr("usage: memcore accept <version> [<version> ...], with " + storeSwitch + "=sqlite")
	}
	var refs []string
	for _, a := range args {
		ref, err := parseRef(a)
		if err != nil {
			return err
		}
		refs = append(refs, ref)
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	defer s.Close()
	var vs []sqlstore.Version
	var ids []string
	for _, ref := range refs {
		v, err := waitingVersion(s, ref)
		if err != nil {
			return err
		}
		vs = append(vs, v)
		ids = append(ids, v.ID)
	}
	env.event().Paths = versionPaths(vs...)
	if err := s.Accept(ids); err != nil {
		return err
	}
	// The files come first, so a print that fails leaves no forgotten script on the path.
	dir, err := storeDir()
	if err != nil {
		return err
	}
	var filesErr error
	if err := syncFiles(s, dir); err != nil {
		filesErr = fmt.Errorf("the versions are accepted, but: %w", err)
	}
	var out strings.Builder
	for _, v := range vs {
		fmt.Fprintf(&out, "Accepted %s@%s.\n", versionPath(v), v.ID[:12])
	}
	_, err = io.WriteString(env.Out, out.String())
	return errors.Join(filesErr, err)
}

// waitingVersion returns the one version whose id starts with ref, of a kind that waits.
func waitingVersion(s *sqlstore.Store, ref string) (sqlstore.Version, error) {
	fit, err := s.VersionsByPrefix(ref)
	if err != nil {
		return sqlstore.Version{}, err
	}
	switch len(fit) {
	case 0:
		return sqlstore.Version{}, inputErrf("no version has an id that starts with %s, so accept accepts nothing: memcore review lists the versions that wait", ref)
	case 1:
	default:
		var ids []string
		for _, v := range fit {
			ids = append(ids, v.ID)
		}
		return sqlstore.Version{}, inputErrf("the reference %s fits %d versions, %s, so accept accepts nothing: give more of the id", ref, len(fit), strings.Join(ids, ", "))
	}
	v := fit[0]
	if !sqlstore.Waits(v.Kind) {
		return sqlstore.Version{}, inputErrf("the version %s is a %s, which needs no accept, so accept accepts nothing: accept takes a skill, a script, a helper or a conventions file", v.ID, v.Kind)
	}
	return v, nil
}
