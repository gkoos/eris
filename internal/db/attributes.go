package db

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
)

// Crawl attribute names written by the Confluence connectors (internal/indexer). They are
// the only connector attributes the index interprets: the crawl filters, the crawl priors
// and the metadata coverage report read these keys, and only for the crawl source types.
// Presence is significant, so a document that does not report a depth does not report zero.
const (
	AttrDepth     = "depth"
	AttrIsSeed    = "isSeed"
	AttrLinksIn   = "linksIn"
	AttrLinksOut  = "linksOut"
	AttrCrawledAt = "crawledAt"
)

const (
	sourceTypeConfluence    = "confluence"
	sourceTypeConfluence2md = "confluence2md"
)

// crawlSourceSuffix is the IN predicate a crawl-specific rule appends to a source type
// column. The values are constants, so appending it to a column name is not a query built
// from input.
const crawlSourceSuffix = ` IN ('confluence', 'confluence2md')`

// isCrawlSourceType reports whether a source type is one of the crawl connectors, the only
// documents that carry the crawl attributes with their established meaning.
func isCrawlSourceType(sourceType string) bool {
	switch strings.TrimSpace(sourceType) {
	case sourceTypeConfluence, sourceTypeConfluence2md:
		return true
	}

	return false
}

// encodeAttributes serializes a document's attributes for storage. encoding/json sorts map
// keys, so the same attributes always produce the same text. An empty or nil map is stored
// as an empty object, and a value that cannot be serialized is an error rather than a
// silently broken row.
func encodeAttributes(attributes map[string]any) (string, error) {
	if len(attributes) == 0 {
		return "{}", nil
	}
	encoded, err := json.Marshal(attributes)
	if err != nil {
		return "", fmt.Errorf("encode document attributes: %w", err)
	}

	return string(encoded), nil
}

// decodeAttributes reads a stored attributes object. Numbers are kept as json.Number, so a
// stored integer comes back as the integer that was stored instead of a float. An empty
// object reads as no attributes at all.
func decodeAttributes(raw string) (map[string]any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return nil, nil
	}

	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.UseNumber()
	var attributes map[string]any
	if err := decoder.Decode(&attributes); err != nil {
		return nil, fmt.Errorf("decode document attributes: %w", err)
	}
	if len(attributes) == 0 {
		return nil, nil
	}

	return attributes, nil
}

// normalizeAttributeMap maps nil and an empty map to the same empty representation, so an
// empty attributes object never makes an otherwise empty metadata block appear.
func normalizeAttributeMap(attributes map[string]any) map[string]any {
	if len(attributes) == 0 {
		return nil
	}

	return attributes
}

// attributeExistsClause is the prefix of every attribute filter predicate: one literal key
// of the stored object, matched without building a JSON path expression from the key.
const attributeExistsClause = `EXISTS (SELECT 1 FROM json_each(d.attributes_json) je WHERE je.key = ? AND`

// attributeClauses turns the attribute filters into SQL predicates, one per key, all of
// which must match. The keys are sorted, so a request always produces the same SQL and the
// same bound arguments.
func attributeClauses(attributes map[string]any) ([]string, []any, error) {
	if len(attributes) == 0 {
		return nil, nil, nil
	}

	keys := make([]string, 0, len(attributes))
	for key := range attributes {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	clauses := make([]string, 0, len(keys))
	args := make([]any, 0, len(keys)*2)
	for _, key := range keys {
		clause, clauseArgs, err := attributePredicate(key, attributes[key])
		if err != nil {
			return nil, nil, err
		}
		clauses = append(clauses, clause)
		args = append(args, clauseArgs...)
	}

	return clauses, args, nil
}

// ValidateAttributeFilter refuses an attribute filter this index cannot evaluate, so a
// caller hears about a bad filter before a query is spent on it.
func ValidateAttributeFilter(attributes map[string]any) error {
	_, _, err := attributeClauses(attributes)

	return err
}

// attributePredicate turns one attribute filter entry into a bound predicate. The value is
// compared as the JSON type it is: a boolean matches on json_each's type, because its value
// is 1 or 0 and would otherwise equal a number; a number matches an integer or a real
// numerically; a string matches text. Arrays, objects and null are not filter values.
func attributePredicate(key string, value any) (string, []any, error) {
	if strings.TrimSpace(key) == "" {
		return "", nil, fmt.Errorf("attribute filter key must not be empty")
	}

	switch typed := value.(type) {
	case string:
		return attributeExistsClause + ` je.type = 'text' AND je.value = ?)`, []any{key, typed}, nil
	case bool:
		return attributeExistsClause + ` je.type = ?)`, []any{key, boolType(typed)}, nil
	case nil:
		return "", nil, fmt.Errorf("attribute filter %q: null is not a filter value", key)
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, json.Number:
		number, err := attributeNumber(value)
		if err != nil {
			return "", nil, fmt.Errorf("attribute filter %q: %w", key, err)
		}

		return attributeExistsClause + ` je.type IN ('integer', 'real') AND je.value = ?)`, []any{key, number}, nil
	default:
		return "", nil, fmt.Errorf("attribute filter %q: only a string, number or boolean can be filtered", key)
	}
}

// boolType is how json_each reports the type of a boolean value.
func boolType(value bool) string {
	if value {
		return "true"
	}

	return "false"
}

// int64Limit is the first float64 past math.MaxInt64, used to keep a float that cannot fit
// an integer from being converted into one.
const int64Limit = 1 << 63

// attributeNumber converts a numeric filter value to the number SQL binds. An integral
// value is bound as an integer and a fractional one as a real; SQLite compares the two
// numerically, so 1 and 1.0 are the same filter value. json.Number is text on the way in,
// which is why it is converted rather than bound as it stands.
func attributeNumber(value any) (any, error) {
	switch typed := value.(type) {
	case json.Number:
		if integer, err := typed.Int64(); err == nil {
			return integer, nil
		}
		parsed, err := typed.Float64()
		if err != nil {
			return nil, fmt.Errorf("%q is not a number", typed.String())
		}

		return normaliseFloat(parsed)
	case int:
		return int64(typed), nil
	case int8:
		return int64(typed), nil
	case int16:
		return int64(typed), nil
	case int32:
		return int64(typed), nil
	case int64:
		return typed, nil
	case uint:
		return uintNumber(uint64(typed)), nil
	case uint8:
		return int64(typed), nil
	case uint16:
		return int64(typed), nil
	case uint32:
		return int64(typed), nil
	case uint64:
		return uintNumber(typed), nil
	case float32:
		return normaliseFloat(float64(typed))
	case float64:
		return normaliseFloat(typed)
	default:
		return nil, fmt.Errorf("%v is not a number", value)
	}
}

// uintNumber keeps a value that fits an integer as one and leaves a larger one as a real,
// which is the best SQLite can compare without arbitrary-precision handling.
func uintNumber(value uint64) any {
	if value <= math.MaxInt64 {
		return int64(value)
	}

	return float64(value)
}

// normaliseFloat binds an integral float as an integer, so a filter of 1.0 and a filter of 1
// become the same bound value and match a stored integer or a stored real alike.
func normaliseFloat(value float64) (any, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, fmt.Errorf("%v is not a JSON number", value)
	}
	if value == math.Trunc(value) && value >= math.MinInt64 && value < int64Limit {
		return int64(value), nil
	}

	return value, nil
}

// crawlNumericClause matches a document of a crawl source that reports a numeric crawl
// attribute satisfying the comparison. A document that does not report it never matches,
// while a reported zero does, so depth 0 stays a valid depth for its own bounds.
func crawlNumericClause(attribute string, comparison string, value int) (string, []any) {
	clause := `(d.source_type` + crawlSourceSuffix + ` AND EXISTS (SELECT 1 FROM json_each(d.attributes_json) je` +
		` WHERE je.key = ? AND je.type IN ('integer', 'real') AND je.value ` + comparison + ` ?))`

	return clause, []any{attribute, value}
}

// crawlBooleanClause matches a document of a crawl source whose boolean crawl attribute has
// the given value. The type is what decides it, so a number can never pass for a boolean.
func crawlBooleanClause(attribute string, value bool) (string, []any) {
	clause := `(d.source_type` + crawlSourceSuffix + ` AND EXISTS (SELECT 1 FROM json_each(d.attributes_json) je` +
		` WHERE je.key = ? AND je.type = ?))`

	return clause, []any{attribute, boolType(value)}
}
