package config

import (
	"encoding/json"
	"fmt"
	"time"
)

// Duration is a time.Duration written with a unit in JSON and the environment: "30m",
// "45s", "2h". A bare number is refused, because time.Duration would read 1800 as
// nanoseconds where an operator means seconds.
type Duration time.Duration

// Duration returns the value as a time.Duration.
func (d Duration) Duration() time.Duration { return time.Duration(d) }

// String renders the value the way it is accepted.
func (d Duration) String() string { return time.Duration(d).String() }

// MarshalJSON writes the unit-suffixed form.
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
		// A bare number lands here. Say what is missing instead of reporting a type
		// mismatch.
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

// ParseDuration parses the form config files, flags and the environment share.
func ParseDuration(text string) (Duration, error) {
	parsed, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: expected a number with a unit, "+
			"like \"30s\", \"30m\" or \"2h\"", text)
	}
	return Duration(parsed), nil
}
