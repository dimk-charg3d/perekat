package macros

import "testing"

func TestTreeContainsJSON(t *testing.T) {
	tree := []byte(`{"nodes":[{"text":"Sign in","bounds":[0,0,100,50]},{"contentDesc":"Close dialog"}]}`)
	if !TreeContains(tree, "sign in") {
		t.Error("text value not found")
	}
	if !TreeContains(tree, "close") {
		t.Error("content-desc value not found")
	}
	if TreeContains(tree, "nodes") {
		t.Error("a key matched, only values should")
	}
	if TreeContains(tree, "missing") {
		t.Error("missing text matched")
	}
	if TreeContains(tree, "  ") || TreeContains(tree, "") {
		t.Error("empty needle matched")
	}
}

func TestTreeContainsXML(t *testing.T) {
	tree := []byte(`<?xml version='1.0' encoding='UTF-8'?>
<hierarchy rotation="0">
  <node index="0" text="Allow &amp; continue" resource-id="com.example:id/ok" bounds="[0,0][10,10]" />
</hierarchy>`)
	if !TreeContains(tree, "allow & continue") {
		t.Error("unescaped attribute text not found")
	}
	if !TreeContains(tree, "com.example") {
		t.Error("resource id not found")
	}
	if TreeContains(tree, "hierarchy") {
		t.Error("an element name matched, only text should")
	}
	if TreeContains(tree, "bounds") {
		t.Error("an attribute name matched, only values should")
	}
	// An adb device's tree arrives as the XML text inside a JSON string.
	quoted := []byte(`"<hierarchy><node text=\"Sign in\" /></hierarchy>"`)
	if !TreeContains(quoted, "sign in") {
		t.Error("XML inside a JSON string not found")
	}
}

func TestTreeContainsFallback(t *testing.T) {
	// Not valid JSON or XML: the raw text is still searched.
	if !TreeContains([]byte(`garbage "Needle" garbage`), "needle") {
		t.Error("raw fallback did not match")
	}
}
