package shop

import (
	"bytes"
	"strings"

	"golang.org/x/net/html"
)

// matcher tells the nodes looked for.
type matcher func(*html.Node) bool

func parseHTML(page []byte) (*html.Node, error) {
	return html.Parse(bytes.NewReader(page))
}

// find returns the first element under n, n included, that m matches, in
// document order, or nil.
func find(n *html.Node, m matcher) *html.Node {
	if n == nil {
		return nil
	}
	if n.Type == html.ElementNode && m(n) {
		return n
	}
	for d := range n.Descendants() {
		if d.Type == html.ElementNode && m(d) {
			return d
		}
	}
	return nil
}

// findAll returns the elements under n that m matches, in document order.
func findAll(n *html.Node, m matcher) []*html.Node {
	var found []*html.Node
	for d := range n.Descendants() {
		if d.Type == html.ElementNode && m(d) {
			found = append(found, d)
		}
	}
	return found
}

func attr(n *html.Node, key string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for c := range strings.FieldsSeq(attr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

func byID(id string) matcher {
	return func(n *html.Node) bool { return attr(n, "id") == id }
}

func byClass(class string) matcher {
	return func(n *html.Node) bool { return hasClass(n, class) }
}

func byAttr(key, val string) matcher {
	return func(n *html.Node) bool { return attr(n, key) == val }
}

// text returns the text under n, outside scripts and styles, with runs of
// spaces made one.
func text(n *html.Node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode:
			b.WriteString(n.Data)
			b.WriteByte(' ')
		case n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style"):
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// rawText returns the text of the children of n as it is, e.g. a script's.
func rawText(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}
