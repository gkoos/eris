package db

import (
	"encoding/json"
	"math"
)

// DocumentMetadata is the metadata of a document as callers see it. Common metadata lives
// in its own fields; the connector-owned values that have no dedicated field are under
// Attributes, which is the same JSON object that was stored. Every field is omitted at its
// zero value: an absent field means "none, or not reported", never an established fact.
type DocumentMetadata struct {
	LastModifiedAt string `json:"lastModifiedAt,omitempty"`
	CreatedAt      string `json:"createdAt,omitempty"`
	ParentID       string `json:"parentId,omitempty"`
	Host           string `json:"host,omitempty"`
	CreatedBy      string `json:"createdBy,omitempty"`
	ModifiedBy     string `json:"modifiedBy,omitempty"`
	Attachments    int    `json:"attachments,omitempty"`
	Comments       int    `json:"comments,omitempty"`
	// Attributes carries the connector attributes. An empty map is normalized to nil, so a
	// document with no metadata at all still omits the whole metadata object.
	Attributes map[string]any `json:"attributes,omitempty"`
}

// Metadata returns the document metadata a search candidate carries.
func (c Candidate) Metadata() DocumentMetadata {
	return DocumentMetadata{
		LastModifiedAt: c.LastModifiedAt,
		CreatedAt:      c.CreatedAt,
		ParentID:       c.ParentID,
		Host:           c.Host,
		CreatedBy:      c.CreatedByName,
		ModifiedBy:     c.ModifiedByName,
		Attachments:    c.Attachments,
		Comments:       c.Comments,
		Attributes:     normalizeAttributeMap(c.Attributes),
	}
}

// Metadata returns the metadata a stored document row carries.
func (doc DocumentRecord) Metadata() DocumentMetadata {
	return DocumentMetadata{
		LastModifiedAt: doc.LastModifiedAt,
		CreatedAt:      doc.CreatedAt,
		ParentID:       doc.ParentID,
		Host:           doc.Host,
		CreatedBy:      doc.CreatedByName,
		ModifiedBy:     doc.ModifiedByName,
		Attachments:    doc.Attachments,
		Comments:       doc.Comments,
		Attributes:     normalizeAttributeMap(doc.Attributes),
	}
}

// CrawlAttributes returns a candidate's attributes when it belongs to one of the crawl
// sources, and nil otherwise. A connector that happens to use the same attribute names on
// another source type is never read as crawl metadata.
func (c Candidate) CrawlAttributes() map[string]any {
	if !isCrawlSourceType(c.SourceType) {
		return nil
	}

	return c.Attributes
}

// CrawlDepth reports the crawl depth and whether the document reports one. A document that
// reports no depth is not at depth zero; it reports nothing.
func (c Candidate) CrawlDepth() (int, bool) {
	return crawlInt(c.CrawlAttributes(), AttrDepth)
}

// CrawlIsSeed reports whether the document is a page a crawl started from. A document that
// does not report seed membership, or reports it as false, is not a seed.
func (c Candidate) CrawlIsSeed() bool {
	attributes := c.CrawlAttributes()
	if attributes == nil {
		return false
	}
	seed, ok := attributes[AttrIsSeed].(bool)

	return ok && seed
}

// CrawlLinksIn reports how many crawl links point at the document. A document that reports
// none, or does not report the attribute, has zero incoming links.
func (c Candidate) CrawlLinksIn() int {
	count, _ := crawlInt(c.CrawlAttributes(), AttrLinksIn)

	return count
}

// crawlInt reads one numeric crawl attribute. The stored value arrives as json.Number
// because the attributes object is decoded with UseNumber; a caller-built candidate may
// carry a Go number instead. A value that is not a number, or not a whole one, is not a
// usable count or depth.
func crawlInt(attributes map[string]any, key string) (int, bool) {
	if attributes == nil {
		return 0, false
	}
	value, ok := attributes[key]
	if !ok {
		return 0, false
	}

	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		if typed != math.Trunc(typed) {
			return 0, false
		}

		return int(typed), true
	case json.Number:
		if integer, err := typed.Int64(); err == nil {
			return int(integer), true
		}
		if parsed, err := typed.Float64(); err == nil && parsed == math.Trunc(parsed) {
			return int(parsed), true
		}
	}

	return 0, false
}
