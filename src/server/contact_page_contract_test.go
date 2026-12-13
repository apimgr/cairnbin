package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/apimgr/cairnbin/src/config"
)

func TestContactChooserAndTypeSpecificForms(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Pages.Contact.Enabled = true
	s := newMinimalServer(cfg)
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates

	render := func(path string) *html.Node {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "http://example.test"+path, nil)
		response := httptest.NewRecorder()
		s.handleContact(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, response.Code)
		}
		doc, err := html.Parse(strings.NewReader(response.Body.String()))
		if err != nil {
			t.Fatalf("parse GET %s: %v", path, err)
		}
		return doc
	}
	main := func(doc *html.Node) *html.Node {
		t.Helper()
		for _, node := range nodesByTag(doc, "main") {
			if attr(node, "id") == "main-content" {
				return node
			}
		}
		t.Fatal("rendered page has no main content")
		return nil
	}
	fieldNames := func(root *html.Node) map[string]bool {
		found := make(map[string]bool)
		var visit func(*html.Node)
		visit = func(node *html.Node) {
			if node.Type == html.ElementNode && (node.Data == "input" || node.Data == "textarea" || node.Data == "select") {
				if name := attr(node, "name"); name != "" {
					found[name] = true
				}
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				visit(child)
			}
		}
		visit(root)
		return found
	}
	visibleFieldOrder := func(root *html.Node) []string {
		var found []string
		var visit func(*html.Node)
		visit = func(node *html.Node) {
			if node.Type == html.ElementNode && (node.Data == "input" || node.Data == "textarea" || node.Data == "select") {
				name := attr(node, "name")
				if name != "" && name != "website" && attr(node, "type") != "hidden" {
					found = append(found, name)
				}
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				visit(child)
			}
		}
		visit(root)
		return found
	}
	requiredNames := func(root *html.Node) map[string]bool {
		found := make(map[string]bool)
		var visit func(*html.Node)
		visit = func(node *html.Node) {
			if node.Type == html.ElementNode && hasHTMLAttribute(node, "required", "") {
				if name := attr(node, "name"); name != "" {
					found[name] = true
				}
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				visit(child)
			}
		}
		visit(root)
		return found
	}
	chooser := main(render("/server/contact"))
	if got := fieldNames(chooser); len(got) != 0 {
		t.Fatalf("contact chooser renders form fields: %v", got)
	}
	chooserSections := nodesByTag(chooser, "section")
	if len(chooserSections) != 3 || attr(chooserSections[0], "aria-labelledby") != "contact-content-heading" || attr(chooserSections[1], "aria-labelledby") != "contact-security-info-heading" || attr(chooserSections[2], "aria-labelledby") != "contact-abuse-info-heading" {
		t.Errorf("chooser must render exactly two informational sections after its form card")
	}
	for _, target := range []string{"/server/contact?type=abuse", "/server/contact?type=dmca", "/server/contact?type=privacy"} {
		found := false
		for _, link := range nodesByTag(chooser, "a") {
			found = found || attr(link, "href") == target
		}
		if !found {
			t.Errorf("chooser does not link to type %q", target)
		}
	}

	tests := []struct {
		typeName string
		want     []string
		required []string
		order    []string
	}{
		{"abuse", []string{"csrf_token", "form_token", "step", "type", "website", "name", "email", "reported_url", "reason", "subject", "message", "captcha_answer", "captcha_id"}, []string{"name", "email", "reported_url", "reason", "subject", "message", "captcha_answer"}, []string{"name", "email", "reported_url", "reason", "subject", "message", "captcha_answer"}},
		{"dmca", []string{"csrf_token", "form_token", "step", "type", "website", "name", "email", "reported_url", "copyrighted_work", "good_faith", "accuracy", "signature", "subject", "message", "captcha_answer", "captcha_id"}, []string{"name", "email", "reported_url", "copyrighted_work", "good_faith", "accuracy", "signature", "subject", "message", "captcha_answer"}, []string{"name", "email", "reported_url", "copyrighted_work", "good_faith", "accuracy", "signature", "subject", "message", "captcha_answer"}},
		{"privacy", []string{"csrf_token", "form_token", "step", "type", "website", "name", "email", "request_kind", "subject", "message", "captcha_answer", "captcha_id"}, []string{"name", "email", "request_kind", "subject", "message", "captcha_answer"}, []string{"name", "email", "request_kind", "subject", "message", "captcha_answer"}},
	}
	for _, test := range tests {
		t.Run(test.typeName, func(t *testing.T) {
			page := main(render("/server/contact?type=" + test.typeName))
			if sections := nodesByTag(page, "section"); len(sections) != 1 {
				t.Errorf("type-specific form has %d sections, want its form card and no extra information cards", len(sections))
			}
			fields := fieldNames(page)
			if len(fields) != len(test.want) {
				t.Errorf("form fields = %v, want exactly %v", fields, test.want)
			}
			for _, name := range test.want {
				if !fields[name] {
					t.Errorf("form omits field %q", name)
				}
			}
			if got := visibleFieldOrder(page); strings.Join(got, ",") != strings.Join(test.order, ",") {
				t.Errorf("visible field order = %v, want %v", got, test.order)
			}
			required := requiredNames(page)
			if len(required) != len(test.required) {
				t.Errorf("required fields = %v, want %v", required, test.required)
			}
			for _, name := range test.required {
				if !required[name] {
					t.Errorf("form does not mark field %q required", name)
				}
			}
			var honeypot *html.Node
			var findHoneypot func(*html.Node)
			findHoneypot = func(node *html.Node) {
				if node.Type == html.ElementNode && node.Data == "input" && attr(node, "name") == "website" {
					honeypot = node
				}
				for child := node.FirstChild; child != nil; child = child.NextSibling {
					findHoneypot(child)
				}
			}
			findHoneypot(page)
			if honeypot == nil {
				t.Fatal("form omits the honeypot field")
			}
			if attr(honeypot, "tabindex") != "-1" || attr(honeypot, "autocomplete") != "off" || hasHTMLAttribute(honeypot, "disabled", "") {
				t.Error("honeypot must be untabbable, have autocomplete disabled, and remain submittable")
			}
			wrapper := honeypot.Parent
			if attr(wrapper, "aria-hidden") != "true" || !strings.Contains(attr(wrapper, "class"), "visually-hidden") {
				t.Error("honeypot must be in a visually hidden aria-hidden wrapper")
			}
			var wrapperElements []string
			for child := wrapper.FirstChild; child != nil; child = child.NextSibling {
				if child.Type == html.ElementNode {
					wrapperElements = append(wrapperElements, child.Data)
				}
			}
			if strings.Join(wrapperElements, ",") != "label,input" {
				t.Error("honeypot wrapper must contain only its label and input")
			}
		})
	}
}

func TestContactProviderCaptchaUsesNoScriptVariantForTextBrowsers(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Pages.Contact.Enabled = true
	cfg.Server.Pages.Contact.Captcha = "recaptcha"
	cfg.Server.Pages.Contact.CaptchaSiteKey = "public-site-key"
	cfg.Server.Pages.Contact.CaptchaSecretKey = "private-secret-key"
	s := newMinimalServer(cfg)
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates
	request := httptest.NewRequest(http.MethodGet, "http://example.test/server/contact?type=privacy", nil)
	request.Header.Set("User-Agent", "Lynx/2.9.0")
	response := httptest.NewRecorder()
	s.handleContact(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("GET /server/contact status = %d", response.Code)
	}
	body := response.Body.String()
	if hasExecutableScriptMarkup(body) {
		t.Fatal("text-browser contact form includes executable script markup")
	}
	if strings.Contains(body, "g-recaptcha") {
		t.Fatal("text-browser contact form includes provider widget markup")
	}
	if !strings.Contains(body, `id="contact-captcha-fallback"`) || !strings.Contains(body, `name="captcha_id"`) {
		t.Fatal("text-browser contact form omits the built-in simple challenge")
	}
}
