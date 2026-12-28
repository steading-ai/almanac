package effect

import (
	"encoding/json"
	"errors"

	"github.com/ivy/almanac/hostile"
)

// Item is which tracker entry a Resolve closes. Named and Filed make one, and the zero Item
// names nothing.
type Item struct {
	name  hostile.Slug
	filed string
}

// Named is the entry the tracker itself calls name, such as an issue's number.
func Named(name hostile.Slug) Item { return Item{name: name} }

// Filed is whatever the same workflow filed under its key, in any earlier run.
func Filed(key string) Item { return Item{filed: key} }

// Name is the tracker's own name for the entry, if that is how it is named.
func (i Item) Name() (hostile.Slug, bool) { return i.name, i.name.String() != "" }

// FiledUnder is the workflow's key the entry was filed under, if that is how it is named.
func (i Item) FiledUnder() (string, bool) { return i.filed, i.filed != "" }

// IsZero reports whether i names nothing.
func (i Item) IsZero() bool { return i == Item{} }

// storedItem is an Item as the outbox stores it. Rows hold this form, so it must not change.
type storedItem struct {
	Named *hostile.Slug `json:"Named,omitempty"`
	Filed *storedFiled  `json:"Filed,omitempty"`
}

type storedFiled struct {
	Key string `json:"key"`
}

// MarshalJSON writes {"Named": "7"} or {"Filed": {"key": "owner/repo"}}.
func (i Item) MarshalJSON() ([]byte, error) {
	if name, ok := i.Name(); ok {
		return json.Marshal(storedItem{Named: &name})
	}
	if key, ok := i.FiledUnder(); ok {
		return json.Marshal(storedItem{Filed: &storedFiled{Key: key}})
	}
	return nil, errNoItem
}

// UnmarshalJSON reads what MarshalJSON writes, and refuses anything that names no entry or two.
func (i *Item) UnmarshalJSON(data []byte) error {
	var stored storedItem
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	var read Item
	switch {
	case stored.Named != nil && stored.Filed == nil:
		read = Named(*stored.Named)
	case stored.Filed != nil && stored.Named == nil:
		read = Filed(stored.Filed.Key)
	}
	if read.IsZero() {
		return errNoItem
	}
	*i = read
	return nil
}

var errNoItem = errors.New(`effect: an item holds exactly one of "Named" or "Filed", and it is not empty`)
