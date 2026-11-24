package config

import (
	"encoding/json"
	"fmt"
	"time"
)

// Duration is a time.Duration that reads and writes as a UNIT-SUFFIXED STRING in
// JSON and in the environment: "30m", "45s", "2h".
//
// It exists because time.Duration's own JSON form is a bare nanosecond count, and a
// nanosecond count is not something an operator writes on purpose. Worse, it is not
// something they can tell they got wrong: "inactivity_timeout": 1800 looks like half
// an hour to anyone who has configured any other tool, and time.Duration would read
// it as 1.8 microseconds. A config file that quietly means a millionth of what it
// says is the failure this type is here to prevent.
//
// So a bare number is REFUSED rather than interpreted. There is no reading of it that
// is safe to guess -- seconds is what the operator meant, nanoseconds is what the Go
// type means, and either choice silently betrays somebody -- and the fix is one
// character of typing once the error says so.
type Duration time.Duration

// Duration returns the value as a time.Duration, for callers that need to use it.
func (d Duration) Duration() time.Duration { return time.Duration(d) }

// String renders the value the same way it is accepted, so a round trip is stable.
func (d Duration) String() string { return time.Duration(d).String() }

// MarshalJSON writes the unit-suffixed form, so a config file this package generates
// is one it can read back and an operator can edit.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// UnmarshalJSON accepts a unit-suffixed string, and null as "leave the default".
func (d *Duration) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil
	}

	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		// A number reaches here, which is the case worth explaining rather than
		// reporting as a type mismatch: the operator wrote something reasonable and
		// needs to be told the one thing missing from it.
		return fmt.Errorf("duration must be a quoted string with a unit, like \"30m\", "+
			"not %s: a bare number has no unit, and guessing one would silently change "+
			"what this setting means", string(data))
	}

	parsed, err := ParseDuration(text)
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

// ParseDuration parses the textual form used by config files, flags and the
// environment, so all three agree on what "30m" means and on how a typo is reported.
func ParseDuration(text string) (Duration, error) {
	parsed, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: expected a number with a unit, "+
			"like \"30s\", \"30m\" or \"2h\"", text)
	}
	return Duration(parsed), nil
}
