package server

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/apimgr/cairnbin/src/common/i18n"
)

type homepageData struct {
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Sections    []homepageSection `json:"sections"`
}

type homepageSection struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Items       []homepageItem `json:"items"`
}

type homepageItem struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	URL         string `json:"url"`
	Description string `json:"description"`
}

type homepageSectionDefinition struct {
	ID    string
	Items []homepageItemDefinition
}

type homepageItemDefinition struct {
	ID  string
	URL string
}

var homepageIDPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

var homepageSectionDefinitions = []homepageSectionDefinition{
	{
		ID: "features",
		Items: []homepageItemDefinition{
			{ID: "create", URL: "/create"},
			{ID: "recent", URL: "/recent"},
			{ID: "api", URL: "/server/help"},
		},
	},
}

func (s *Server) resolveHomepage(r *http.Request) (homepageData, error) {
	lang := i18n.LangFromRequest(r)
	data := homepageData{
		Title:       i18n.TranslateFormat(lang, "homepage.title", i18n.Args("project_name", footerProjectName)),
		Description: i18n.Translate(lang, "homepage.description"),
		Sections:    make([]homepageSection, 0, len(homepageSectionDefinitions)),
	}
	for _, definition := range homepageSectionDefinitions {
		section := homepageSection{
			ID:          definition.ID,
			Title:       i18n.Translate(lang, fmt.Sprintf("homepage.sections.%s.title", definition.ID)),
			Description: i18n.Translate(lang, fmt.Sprintf("homepage.sections.%s.description", definition.ID)),
			Items:       make([]homepageItem, 0, len(definition.Items)),
		}
		for _, itemDefinition := range definition.Items {
			prefix := fmt.Sprintf("homepage.sections.%s.items.%s", definition.ID, itemDefinition.ID)
			itemURL := itemDefinition.URL
			if strings.HasPrefix(itemDefinition.URL, "/") {
				itemURL = strings.TrimRight(s.assetPrefix(r), "/") + itemDefinition.URL
			}
			section.Items = append(section.Items, homepageItem{
				ID:          itemDefinition.ID,
				Label:       i18n.Translate(lang, prefix+".label"),
				URL:         itemURL,
				Description: i18n.Translate(lang, prefix+".description"),
			})
		}
		data.Sections = append(data.Sections, section)
	}
	if err := validateHomepage(data); err != nil {
		return homepageData{}, err
	}
	return data, nil
}

func validateHomepage(data homepageData) error {
	sectionIDs := make(map[string]struct{}, len(data.Sections))
	for _, section := range data.Sections {
		if !homepageIDPattern.MatchString(section.ID) {
			return fmt.Errorf("homepage section ID %q is not a lowercase slug", section.ID)
		}
		if _, exists := sectionIDs[section.ID]; exists {
			return fmt.Errorf("homepage section ID %q is duplicated", section.ID)
		}
		sectionIDs[section.ID] = struct{}{}

		itemIDs := make(map[string]struct{}, len(section.Items))
		for _, item := range section.Items {
			if !homepageIDPattern.MatchString(item.ID) {
				return fmt.Errorf("homepage item ID %q is not a lowercase slug", item.ID)
			}
			if _, exists := itemIDs[item.ID]; exists {
				return fmt.Errorf("homepage item ID %q is duplicated in section %q", item.ID, section.ID)
			}
			itemIDs[item.ID] = struct{}{}
			if err := validateHomepageURL(item.URL); err != nil {
				return fmt.Errorf("homepage item %q in section %q has an invalid URL: %w", item.ID, section.ID, err)
			}
		}
	}
	return nil
}

func validateHomepageURL(raw string) error {
	if raw == "" || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "\\\r\n\t") {
		return fmt.Errorf("URL is empty or contains invalid whitespace")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("URL cannot be parsed")
	}
	if u.Scheme == "" && u.Host == "" {
		if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, "/\\") || u.Opaque != "" {
			return fmt.Errorf("URL must be a same-origin absolute path or HTTPS URL")
		}
		return nil
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return fmt.Errorf("URL must be a same-origin absolute path or HTTPS URL")
	}
	return nil
}
