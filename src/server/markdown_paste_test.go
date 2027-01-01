package server

import (
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/model"
)

func TestRenderPasteMarkdownSanitizesUserContent(t *testing.T) {
	got := string(renderPasteMarkdown("# Heading\n\n<script>alert(1)</script>\n\n**safe**"))
	if !strings.Contains(got, "<h1>Heading</h1>") || !strings.Contains(got, "<strong>safe</strong>") {
		t.Fatalf("markdown preview missing expected formatting: %s", got)
	}
	if strings.Contains(got, "<script>") {
		t.Fatalf("markdown preview retained executable HTML: %s", got)
	}
}

func TestClassifyPasteContentLabelsSupportedFormats(t *testing.T) {
	tests := []struct {
		name, title, language, contentType, wantLabel, wantLabelKey string
		wantMarkdown, wantImage, wantPDF, wantBinary                bool
	}{
		{"docx", "report.docx", "text", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "DOCX", "paste.format_document", false, false, false, true},
		{"markdown", "notes.md", "markdown", "", "", "paste.format_markdown", true, false, false, false},
		{"image", "photo.png", "text", "image/png", "PNG", "paste.format_image", false, true, false, false},
		{"json with charset", "data.json", "text", "application/json; charset=utf-8", "", "paste.format_json", false, false, false, false},
		{"pdf", "report.pdf", "text", "application/pdf", "", "paste.format_pdf", false, false, true, false},
		{"gzip archive", "backup.gz", "text", "application/gzip", "", "paste.format_archive", false, false, false, true},
		{"zip archive", "archive.zip", "text", "application/zip", "", "paste.format_archive", false, false, false, true},
		{"octet stream", "unknown.bin", "text", "application/octet-stream", "", "paste.format_binary", false, false, false, true},
		{"opendocument text", "report.odt", "text", "application/vnd.oasis.opendocument.text", "ODT", "paste.format_document", false, false, false, true},
		{"unknown vendor document", "report.bin", "text", "application/vnd.example.unknown", "", "paste.format_document", false, false, false, true},
		{"unknown application type", "payload.bin", "text", "application/x-example", "", "paste.format_file", false, false, false, true},
		{"text", "notes.txt", "text", "", "", "paste.format_text", false, false, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := classifyPasteContent(&model.Paste{Title: tt.title, Language: tt.language, ContentType: tt.contentType})
			if got.ContentLabel != tt.wantLabel || got.ContentLabelKey != tt.wantLabelKey || got.IsMarkdown != tt.wantMarkdown || got.IsImage != tt.wantImage || got.IsPDF != tt.wantPDF || got.IsBinary != tt.wantBinary {
				t.Errorf("classification = {label:%q labelKey:%q markdown:%t image:%t pdf:%t binary:%t}, want {label:%q labelKey:%q markdown:%t image:%t pdf:%t binary:%t}", got.ContentLabel, got.ContentLabelKey, got.IsMarkdown, got.IsImage, got.IsPDF, got.IsBinary, tt.wantLabel, tt.wantLabelKey, tt.wantMarkdown, tt.wantImage, tt.wantPDF, tt.wantBinary)
			}
		})
	}
}

func TestRecentPasteViewsUseLocalizedContentLabels(t *testing.T) {
	views := recentPasteViews([]model.PasteListItem{
		{Title: "data.json", Language: "text", ContentType: "application/json; charset=utf-8"},
		{Title: "archive.zip", Language: "text", ContentType: "application/zip"},
		{Title: "report.doc", Language: "text", ContentType: "application/msword"},
	})
	want := []struct {
		label string
		key   string
	}{
		{"", "paste.format_json"},
		{"", "paste.format_archive"},
		{"DOC", "paste.format_document"},
	}
	if len(views) != len(want) {
		t.Fatalf("recent paste views = %d, want %d", len(views), len(want))
	}
	for i, expected := range want {
		if views[i].ContentLabel != expected.label || views[i].ContentLabelKey != expected.key {
			t.Errorf("view %d labels = %q/%q, want %q/%q", i, views[i].ContentLabel, views[i].ContentLabelKey, expected.label, expected.key)
		}
	}
}

func TestPasteContentTypeLabelsExistInEveryLocale(t *testing.T) {
	keys := []string{
		"paste.format_archive", "paste.format_audio", "paste.format_binary", "paste.format_document",
		"paste.format_file", "paste.format_image", "paste.format_json", "paste.format_markdown",
		"paste.format_pdf", "paste.format_presentation", "paste.format_spreadsheet", "paste.format_text", "paste.format_video",
	}
	for _, lang := range i18n.Languages() {
		for _, key := range keys {
			if got := i18n.Translate(lang.Code, key); got == key {
				t.Errorf("locale %s is missing %s", lang.Code, key)
			}
		}
	}
}
