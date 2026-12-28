package confluence

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// ExtractPageIDsFromADFWithStats extracts host-scoped Confluence page references
// from ADF JSON by scanning link mark href attributes and inlineCard/blockCard url
// attributes. sourceHost is the host of the page the ADF came from (used for
// relative links); allowedHosts is the set of hosts considered in scope. Returns
// how many absolute links were skipped because their host was out of scope.
func ExtractPageIDsFromADFWithStats(adfJSON, sourceHost string, allowedHosts []string) ([]PageRef, int) {
	hrefRegex := regexp.MustCompile(`"href"\s*:\s*("(?:[^"\\]|\\.)*")`)
	urlRegex := regexp.MustCompile(`"url"\s*:\s*("(?:[^"\\]|\\.)*")`)

	seen := make(map[string]bool)
	var refs []PageRef
	externalSkipped := 0

	allowed := make(map[string]bool, len(allowedHosts))
	for _, h := range allowedHosts {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			allowed[h] = true
		}
	}
	sourceHost = strings.ToLower(strings.TrimSpace(sourceHost))

	for _, re := range []*regexp.Regexp{hrefRegex, urlRegex} {
		for _, match := range re.FindAllStringSubmatch(adfJSON, -1) {
			if len(match) < 2 {
				continue
			}
			var decoded string
			if err := json.Unmarshal([]byte(match[1]), &decoded); err != nil {
				continue
			}
			target := strings.TrimSpace(decoded)
			ref, external, inScope := crawlTargetRef(target, sourceHost, allowed)
			if !inScope {
				if external {
					externalSkipped++
				}
				continue
			}
			if ref.ID <= 0 {
				continue
			}
			key := ref.Key()
			if !seen[key] {
				seen[key] = true
				refs = append(refs, ref)
			}
		}
	}

	return refs, externalSkipped
}

// ExtractPageIDFromURL extracts the numeric page ID from various Confluence URL formats
// Handles:
// - /spaces/{space}/pages/{id}/{title}
// - /wiki/pages/viewpage.action?pageId={id}
// - /wiki/spaces/{spaceId}/pages/{id}/?draftShareId=...
// - /spaces/{space}/pages/edit-v2/{id}#{anchor} (same-page heading links)
// - /wiki/pages/{id}
// - Full URLs with host
// Returns 0 if no valid ID found
func ExtractPageIDFromURL(urlStr string) int64 {
	if urlStr == "" {
		return 0
	}

	// Parse as URL to extract components
	u, err := url.Parse(urlStr)
	if err != nil {
		// Try as path-only string
		return extractIDFromPath(urlStr)
	}

	// Try query parameters first (pageId=...)
	if pageIDStr := u.Query().Get("pageId"); pageIDStr != "" {
		if id, err := strconv.ParseInt(pageIDStr, 10, 64); err == nil {
			return id
		}
	}

	// Try path extraction
	return extractIDFromPath(u.Path)
}

// extractIDFromPath extracts page ID from URL path component
// Handles patterns:
// - /spaces/SFD/pages/6511563548/...
// - /wiki/spaces/4930699280/pages/6511563548/...
// - /spaces/SFD/pages/edit-v2/6511563548#Anchor (same-page heading links)
// - /wiki/pages/edit-v2/6511563548 and /wiki/pages/6511563548
// - /wiki/pages/viewpage.action?pageId=... (handled by the query-parameter path)
func extractIDFromPath(path string) int64 {
	// Pattern 1: /spaces/{KEY}/pages/{ID}/ or /wiki/spaces/{KEY}/pages/{ID}/
	// This catches both /spaces/SFD/pages/6511563548 and
	// /wiki/spaces/SFD/pages/6511563548, plus the editor's /pages/edit-v2/{ID}
	// form that Confluence uses for links to headings on the page itself.
	spacesPageRegex := regexp.MustCompile(`/(?:wiki/)?spaces/[^/]+/pages/(?:edit-v2/)?(\d+)`)
	if match := spacesPageRegex.FindStringSubmatch(path); len(match) > 1 {
		if id, err := strconv.ParseInt(match[1], 10, 64); err == nil {
			return id
		}
	}

	// Pattern 2: /pages/{ID} without a space segment, with or without the
	// /edit-v2/ segment: /wiki/pages/6511563548.
	pagesRegex := regexp.MustCompile(`/(?:wiki/)?pages/(?:edit-v2/)?(\d+)`)
	if match := pagesRegex.FindStringSubmatch(path); len(match) > 1 {
		if id, err := strconv.ParseInt(match[1], 10, 64); err == nil {
			return id
		}
	}

	return 0
}

// DedupPageIDs removes duplicate page IDs while preserving order
func DedupPageIDs(pageIDs []int64) []int64 {
	seen := make(map[int64]bool)
	var result []int64
	for _, id := range pageIDs {
		if !seen[id] {
			seen[id] = true
			result = append(result, id)
		}
	}
	return result
}

// DedupPageRefs removes duplicate page references while preserving order.
func DedupPageRefs(refs []PageRef) []PageRef {
	seen := make(map[string]bool)
	var result []PageRef
	for _, r := range refs {
		k := r.Key()
		if !seen[k] {
			seen[k] = true
			result = append(result, r)
		}
	}
	return result
}

// ExtractPageRefFromURL extracts the host-scoped page reference from a
// Confluence URL. Relative links (no host) resolve to sourceHost.
func ExtractPageRefFromURL(urlStr, sourceHost string) PageRef {
	id := ExtractPageIDFromURL(urlStr)
	if id <= 0 {
		return PageRef{}
	}
	u, err := url.Parse(urlStr)
	if err != nil || u.Host == "" {
		return PageRef{Host: sourceHost, ID: id}
	}
	return PageRef{Host: strings.ToLower(u.Host), ID: id}
}

// crawlTargetRef classifies a link target. It returns the host-scoped page
// reference, whether the target is external (host not in the allowed set), and
// whether the target is in crawl scope.
func crawlTargetRef(target, sourceHost string, allowed map[string]bool) (PageRef, bool, bool) {
	u, err := url.Parse(target)
	if err != nil {
		// Unparseable: treat slash-prefixed values as in-scope relative links.
		if strings.HasPrefix(target, "/") {
			return PageRef{Host: sourceHost, ID: ExtractPageIDFromURL(target)}, false, true
		}
		return PageRef{}, false, false
	}

	id := ExtractPageIDFromURL(target)

	// Relative links are in-scope and belong to the source host.
	if u.Host == "" {
		return PageRef{Host: sourceHost, ID: id}, false, true
	}

	host := strings.ToLower(u.Host)
	if allowed[host] {
		return PageRef{Host: host, ID: id}, false, true
	}
	return PageRef{}, true, false
}

// HasChildrenMacro reports whether the ADF JSON contains a Confluence "children"
// extension node (the built-in "Child pages" macro). When present the crawler
// should fetch child pages via the API and add them to the outgoing link set.
func HasChildrenMacro(adfJSON string) bool {
	if !strings.Contains(adfJSON, `"children"`) {
		return false
	}

	var doc adfNode
	if err := json.Unmarshal([]byte(adfJSON), &doc); err != nil {
		return false
	}

	found := false
	var walk func(adfNode)
	walk = func(n adfNode) {
		if n.Type == "extension" {
			if ek, _ := n.Attrs["extensionKey"].(string); ek == "children" {
				found = true
			}
		}
		for _, child := range n.Content {
			walk(child)
		}
	}
	walk(doc)

	return found
}

// adfNode is a minimal ADF node used only for CQL extraction.
type adfNode struct {
	Type    string         `json:"type"`
	Attrs   map[string]any `json:"attrs"`
	Content []adfNode      `json:"content"`
}

// ExtractContentByLabelCQLs returns the CQL query strings from all
// "contentbylabel" extension nodes in the ADF document. Each such
// node stores its CQL under attrs.parameters.macroParams.cql.value.
func ExtractContentByLabelCQLs(adfJSON string) []string {
	// Fast pre-check — avoid full JSON parse when macro is absent.
	if !strings.Contains(adfJSON, `"contentbylabel"`) {
		return nil
	}

	var doc adfNode
	if err := json.Unmarshal([]byte(adfJSON), &doc); err != nil {
		return nil
	}

	var results []string
	var walk func(adfNode)
	walk = func(n adfNode) {
		if n.Type == "extension" {
			if ek, _ := n.Attrs["extensionKey"].(string); ek == "contentbylabel" {
				if cql := cqlFromMacroParams(n.Attrs); cql != "" {
					results = append(results, cql)
				}
			}
		}
		for _, child := range n.Content {
			walk(child)
		}
	}
	walk(doc)
	return results
}

// cqlFromMacroParams drills into the nested ADF macro params structure:
//
//	attrs.parameters.macroParams.cql.value
func cqlFromMacroParams(attrs map[string]any) string {
	params, _ := attrs["parameters"].(map[string]any)
	if params == nil {
		return ""
	}
	macroParams, _ := params["macroParams"].(map[string]any)
	if macroParams == nil {
		return ""
	}
	cqlEntry, _ := macroParams["cql"].(map[string]any)
	if cqlEntry == nil {
		return ""
	}
	v, _ := cqlEntry["value"].(string)
	return v
}
