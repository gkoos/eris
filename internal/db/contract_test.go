package db

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// jsonObjectKeys marshals a value and returns the sorted top-level keys of the JSON object
// it produced. Decoding into a map keeps each key exactly as it was written, where a struct
// decode would match field names case-insensitively and hide a casing mistake.
func jsonObjectKeys(t *testing.T, value any) []string {
	t.Helper()

	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &object); err != nil {
		t.Fatalf("decode %s: %v", encoded, err)
	}

	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	return keys
}

// TestSearchFiltersEchoUsesGoFieldNames pins the echoed request.Filters block. The echo is a
// dump of the Go filter struct, so every key is the field name as written, the fields without
// omitempty (ContainerKey, ExternalID, FromDate, ToDate and the internal Candidate) are
// always present, and the rest stay absent until they are set.
func TestSearchFiltersEchoUsesGoFieldNames(t *testing.T) {
	filters := SearchFilters{
		ContainerKey: "ENG",
		Containers:   []string{"ENG", "OPS"},
		ExternalID:   "1001",
		Attributes:   map[string]any{"status": "Done", "priority": 1},
	}
	want := []string{"Attributes", "Candidate", "ContainerKey", "Containers", "ExternalID", "FromDate", "ToDate"}
	if got := jsonObjectKeys(t, filters); !reflect.DeepEqual(got, want) {
		t.Fatalf("filter keys = %v, want %v", got, want)
	}

	encoded, err := json.Marshal(filters)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// The attribute filter keeps the object the caller supplied, under the Go field name.
	if !strings.Contains(string(encoded), `"Attributes":{"priority":1,"status":"Done"}`) {
		t.Fatalf("encoded = %s, want the attribute filter echoed as an object", encoded)
	}

	empty := []string{"Candidate", "ContainerKey", "ExternalID", "FromDate", "ToDate"}
	if got := jsonObjectKeys(t, SearchFilters{}); !reflect.DeepEqual(got, empty) {
		t.Fatalf("empty filter keys = %v, want %v", got, empty)
	}
}
