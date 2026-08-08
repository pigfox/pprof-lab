package capture

import "fmt"

// UnknownKindError is returned when a conversion is asked for a profile kind
// this package has no value mapping for. It is a distinct type rather than a
// formatted string so a caller can tell a programming mistake (a new kind added
// without a mapping) apart from a malformed profile.
type UnknownKindError struct {
	Kind Kind
}

func (e *UnknownKindError) Error() string {
	return fmt.Sprintf("capture: no value mapping for profile kind %q", e.Kind)
}

// ValueIndexError is returned when a profile does not carry the value index its
// kind expects.
//
// THIS IS WORTH A TYPED ERROR because it is the failure that would otherwise be
// silent: a runtime change to a profile's value layout would make the converter
// read a different quantity than the one it labels, and the tree would still
// render. Failing loudly on the shape is what keeps the unit honest.
type ValueIndexError struct {
	Kind  Kind
	Index int
	Have  int
}

func (e *ValueIndexError) Error() string {
	return fmt.Sprintf(
		"capture: profile kind %q needs value index %d but the profile carries only %d sample types",
		e.Kind, e.Index, e.Have)
}
