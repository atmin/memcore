package commands

import (
	"strings"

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
