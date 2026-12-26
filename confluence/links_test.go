package confluence

import (
	"slices"
	"testing"
)

func TestExtractPageIDsFromADFDecodesEscapedLinks(t *testing.T) {
	adf := `{"type":"doc","content":[` +
		`{"type":"text","text":"x","marks":[{"type":"link","attrs":{"href":"https:\/\/tenant.atlassian.net\/wiki\/spaces\/S\/pages\/42\/Escaped"}}]},` +
		`{"type":"inlineCard","attrs":{"url":"/wiki/pages/viewpage.action?pageId=43\u0026foo=bar"}}]}`
	refs, _ := ExtractPageIDsFromADFWithStats(adf, "tenant.atlassian.net", []string{"tenant.atlassian.net"})
	if ids := refIDs(refs); !slices.Equal(ids, []int64{42, 43}) {
		t.Fatalf("ids = %v, want [42 43] from the escaped links", ids)
	}
}

func TestHasChildrenMacroIgnoresJSONFormatting(t *testing.T) {
	macro := "{\n\"type\":\"doc\",\n\"content\":[{\"type\":\"extension\",\"attrs\":{\"extensionKey\"\t:\t\"children\"}}]\n}"
	if !HasChildrenMacro(macro) {
		t.Fatal("want the children macro detected whatever the JSON formatting")
	}
	text := `{"type":"doc","content":[{"type":"text","text":"children"}]}`
	if HasChildrenMacro(text) {
		t.Fatal("plain text must not look like the children macro")
	}
}
