package main

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

const pageHTMLDepth = 80

type pageMarkdownWriter struct {
	ctx       context.Context
	base      *url.URL
	out       strings.Builder
	links     []pageLink
	seenLinks map[string]bool
	truncated bool
}

// Check the batch deadline during both HTML parsing and extraction.
type pageHTMLReader struct {
	ctx context.Context
	io.Reader
}

func (r pageHTMLReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(buffer)
}

func pageMarkdown(ctx context.Context, reader io.Reader, base *url.URL) (title, markdown string, links []pageLink, truncated bool, err error) {
	document, err := html.Parse(pageHTMLReader{ctx: ctx, Reader: reader})
	if err != nil {
		if ctx.Err() != nil {
			return "", "", nil, false, ctx.Err()
		}
		return "", "", nil, false, fmt.Errorf("could not parse page HTML: %w", err)
	}
	var body, main, article *html.Node
	var visit func(*html.Node, int)
	visit = func(node *html.Node, depth int) {
		if depth > pageHTMLDepth || skipPageHTML(node) || ctx.Err() != nil {
			return
		}
		if node.Type == html.ElementNode {
			switch {
			case node.Data == "title" && title == "":
				title = pageUTF8Prefix(pageNodeText(node, 512), 512)
				return
			case node.Data == "body":
				body = node
			case (node.Data == "main" || pageAttr(node, "role") == "main") && main == nil:
				main = node
			case node.Data == "article" && article == nil:
				article = node
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child, depth+1)
		}
	}
	visit(document, 0)
	content := main
	if content == nil {
		content = article
	}
	if content == nil {
		content = body
	}
	if content == nil {
		content = document
	}
	writer := pageMarkdownWriter{ctx: ctx, base: base, seenLinks: make(map[string]bool)}
	writer.render(content, 0)
	if ctx.Err() != nil {
		return "", "", nil, false, ctx.Err()
	}

	var lines []string
	for line := range strings.SplitSeq(writer.out.String(), "\n") {
		line = strings.TrimRight(line, " \t\r")
		if line != "" || (len(lines) != 0 && lines[len(lines)-1] != "") {
			lines = append(lines, line)
		}
	}
	return title, strings.Trim(strings.Join(lines, "\n"), "\n"), writer.links, writer.truncated, nil
}

func pageAttr(node *html.Node, name string) string {
	for _, a := range node.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

func skipPageHTML(node *html.Node) bool {
	if node.Type != html.ElementNode {
		return false
	}
	switch node.Data {
	case "script", "style", "noscript", "iframe", "svg", "template", "nav", "footer", "aside", "form":
		return true
	}
	for _, attr := range node.Attr {
		if attr.Key == "hidden" || (attr.Key == "aria-hidden" && attr.Val == "true") {
			return true
		}
	}
	return false
}

func pageNodeText(node *html.Node, limit int) string {
	var out strings.Builder
	var visit func(*html.Node, int)
	visit = func(current *html.Node, depth int) {
		if depth > pageHTMLDepth || out.Len() >= limit || skipPageHTML(current) {
			return
		}
		if current.Type == html.TextNode {
			out.WriteString(pageUTF8Prefix(current.Data, limit-out.Len()))
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			visit(child, depth+1)
		}
	}
	visit(node, 0)
	return strings.Join(strings.Fields(out.String()), " ")
}

var pageMarkdownEscape = strings.NewReplacer("\\", "\\\\", "<", "&lt;", ">", "&gt;", "[", "\\[", "]", "\\]")

func (w *pageMarkdownWriter) write(value string) {
	remaining := pageReadMaxMarkdown - w.out.Len()
	if len(value) > remaining {
		w.out.WriteString(pageUTF8Prefix(value, remaining))
		w.truncated = true
		return
	}
	w.out.WriteString(value)
}

func (w *pageMarkdownWriter) render(node *html.Node, depth int) {
	if depth > pageHTMLDepth || w.truncated || w.ctx.Err() != nil || skipPageHTML(node) {
		return
	}
	if node.Type == html.TextNode {
		text := strings.Join(strings.Fields(node.Data), " ")
		if strings.TrimLeftFunc(node.Data, unicode.IsSpace) != node.Data {
			text = " " + text
		}
		if strings.TrimRightFunc(node.Data, unicode.IsSpace) != node.Data {
			text += " "
		}
		w.write(pageMarkdownEscape.Replace(text))
		return
	}
	switch node.Data {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		w.write("\n\n" + strings.Repeat("#", int(node.Data[1]-'0')) + " " + pageMarkdownEscape.Replace(pageNodeText(node, 1024)) + "\n\n")
		return
	case "a":
		w.renderLink(node, depth)
		return
	case "br":
		w.write("\n")
		return
	case "table":
		w.renderTable(node)
		return
	case "li":
		w.write("\n- ")
	case "p", "section", "article", "div", "blockquote", "pre", "ul", "ol":
		w.write("\n\n")
	}
	for child := node.FirstChild; child != nil && !w.truncated; child = child.NextSibling {
		w.render(child, depth+1)
	}
	switch node.Data {
	case "p", "section", "article", "div", "blockquote", "pre", "ul", "ol":
		w.write("\n\n")
	}
}

func (w *pageMarkdownWriter) renderTable(table *html.Node) {
	w.write("\n\n")
	first := true
	var rows func(*html.Node)
	rows = func(parent *html.Node) {
		for node := parent.FirstChild; node != nil && !w.truncated && w.ctx.Err() == nil; node = node.NextSibling {
			if skipPageHTML(node) {
				continue
			}
			switch node.Data {
			case "tbody", "thead", "tfoot":
				rows(node)
			case "tr":
				var cells []string
				for cell := node.FirstChild; cell != nil && len(cells) < 20; cell = cell.NextSibling {
					if (cell.Data == "td" || cell.Data == "th") && !skipPageHTML(cell) {
						text := pageMarkdownEscape.Replace(pageNodeText(cell, 512))
						cells = append(cells, strings.ReplaceAll(text, "|", "\\|"))
					}
				}
				if len(cells) != 0 {
					w.write("| " + strings.Join(cells, " | ") + " |\n")
					if first {
						w.write("|" + strings.Repeat(" --- |", len(cells)) + "\n")
						first = false
					}
				}
			}
		}
	}
	rows(table)
	w.write("\n")
}

func (w *pageMarkdownWriter) renderLink(node *html.Node, depth int) {
	label := pageNodeText(node, 200)
	if label != "" {
		if relative, err := url.Parse(strings.TrimSpace(pageAttr(node, "href"))); err == nil && relative.String() != "" {
			link := w.base.ResolveReference(relative)
			if target, err := parsePageURL(link.String()); err == nil {
				href := target.String()
				if len(w.links) < pageReadMaxLinks && !w.seenLinks[href] {
					w.links = append(w.links, pageLink{Label: label, URL: href})
					w.seenLinks[href] = true
				}
				w.write("[" + pageMarkdownEscape.Replace(label) + "](<" + strings.ReplaceAll(href, ">", "%3E") + ">)")
				return
			}
		}
	}
	for child := node.FirstChild; child != nil && !w.truncated; child = child.NextSibling {
		w.render(child, depth+1)
	}
}
