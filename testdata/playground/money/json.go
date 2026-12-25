package money

import "fmt"

// MarshalJSON is only called by encoding/json.
func (a Amount) MarshalJSON() ([]byte, error) {
	return []byte(fmt.Sprintf(`"%d.%02d"`, a.Cents/100, a.Cents%100)), nil
}
