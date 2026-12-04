package commands

// fetchedRef is where a fetch lands the main branch of the remote, before memcore accepts it.
const fetchedRef = "refs/memcore/fetched/main"

// rewritten is the marker of a remote that lacks the accepted history.
type rewritten struct{ accepted, fetched string }

// short returns the first seven characters of a commit.
func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
