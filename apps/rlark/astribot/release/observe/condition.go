package observe

import (
	"encoding/json"
	"fmt"
)

// Condition is a check of Checks by name, or a check of LevelChecks with the level it is asked for.
type Condition struct {
	Check string
	Level int32
}

func (c *Condition) UnmarshalJSON(data []byte) error {
	if json.Unmarshal(data, &c.Check) == nil {
		return nil
	}
	var entry map[string]json.RawMessage
	if err := json.Unmarshal(data, &entry); err != nil {
		return err
	}
	if len(entry) != 1 {
		return fmt.Errorf("%s is not one check with its level", data)
	}
	for name, value := range entry {
		c.Check = name
		return json.Unmarshal(value, &c.Level)
	}
	return nil
}

func (c Condition) String() string {
	if c.Level > 0 {
		return fmt.Sprintf("%s: %d", c.Check, c.Level)
	}
	return c.Check
}

// Known: the condition names a check of Checks, or one of LevelChecks with its level.
func (c Condition) Known() bool {
	_, plain := Checks[c.Check]
	_, levelled := LevelChecks[c.Check]
	return plain && c.Level == 0 || levelled && c.Level > 0
}

// Verify runs the check a condition names.
func (c Condition) Verify(baseline, current Snapshot, written map[string]string) Result {
	if c.Level > 0 {
		return LevelChecks[c.Check](current, c.Level)
	}
	return Checks[c.Check](baseline, current, written)
}
