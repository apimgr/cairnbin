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
	Title         string            `json:"title"`
	Description   string            `json:"description"`
	Badge         *homepageBadge    `json:"badge"`
	LeadComponent *string           `json:"lead_component"`
	Actions       []homepageAction  `json:"actions"`
	Stats         []homepageStat    `json:"stats"`
	Sections      []homepageSection `json:"sections"`
}

type homepageBadge struct {
	Label  string `json:"label"`
	Status string `json:"status"`
}

type homepageStat struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value string `json:"value"`
}

type homepageAction struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	URL     string `json:"url"`
	Primary bool   `json:"primary"`
}

type homepageSection struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Items       []homepageItem `json:"items"`
	Component   string         `json:"component,omitempty"`
}

type homepageItem struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	URL         *string `json:"url"`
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

var homepageSectionDefinitions = []homepageSectionDefinition{}

var homepageActionDefinitions = []homepageActionDefinition{
	{ID: "create", URL: "/create", Primary: true},
	{ID: "recent", URL: "/recent"},
}

type homepageActionDefinition struct {
	ID      string
	URL     string
	Primary bool
}

func (s *Server) resolveHomepage(r *http.Request) (homepageData, error) {
	lang := i18n.LangFromRequest(r)
	data := homepageData{
		Title:       i18n.TranslateFormat(lang, "homepage.title", i18n.Args("project_name", footerProjectName)),
		Description: i18n.Translate(lang, "homepage.description"),
		Actions:     make([]homepageAction, 0, len(homepageActionDefinitions)),
		Stats:       make([]homepageStat, 0),
		Sections:    make([]homepageSection, 0, len(homepageSectionDefinitions)),
	}
	for _, definition := range homepageActionDefinitions {
		actionURL := definition.URL
		if strings.HasPrefix(actionURL, "/") {
			actionURL = strings.TrimRight(s.assetPrefix(r), "/") + actionURL
		}
		data.Actions = append(data.Actions, homepageAction{ID: definition.ID, Label: i18n.Translate(lang, "homepage.actions."+definition.ID+".label"), URL: actionURL, Primary: definition.Primary})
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
			var itemURL *string
			if itemDefinition.URL != "" {
				resolvedURL := itemDefinition.URL
				if strings.HasPrefix(resolvedURL, "/") {
					resolvedURL = strings.TrimRight(s.assetPrefix(r), "/") + resolvedURL
				}
				itemURL = &resolvedURL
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
	if len(data.Actions) > 2 {
		return fmt.Errorf("homepage has more than two actions")
	}
	actionIDs := make(map[string]struct{}, len(data.Actions))
	for index, action := range data.Actions {
		if !homepageIDPattern.MatchString(action.ID) {
			return fmt.Errorf("homepage action ID %q is not a lowercase slug", action.ID)
		}
		if _, exists := actionIDs[action.ID]; exists {
			return fmt.Errorf("homepage action ID %q is duplicated", action.ID)
		}
		actionIDs[action.ID] = struct{}{}
		if action.Primary && index != 0 {
			return fmt.Errorf("only the first homepage action may be primary")
		}
		if err := validateHomepageURL(action.URL); err != nil {
			return fmt.Errorf("homepage action %q has an invalid URL: %w", action.ID, err)
		}
	}
	sectionIDs := make(map[string]struct{}, len(data.Sections))
	for _, section := range data.Sections {
		if !homepageIDPattern.MatchString(section.ID) {
			return fmt.Errorf("homepage section ID %q is not a lowercase slug", section.ID)
		}
		if _, exists := sectionIDs[section.ID]; exists {
			return fmt.Errorf("homepage section ID %q is duplicated", section.ID)
		}
		sectionIDs[section.ID] = struct{}{}

		if section.Component != "" && len(section.Items) > 0 {
			return fmt.Errorf("homepage section %q cannot have both items and a component", section.ID)
		}
		itemIDs := make(map[string]struct{}, len(section.Items))
		for _, item := range section.Items {
			if !homepageIDPattern.MatchString(item.ID) {
				return fmt.Errorf("homepage item ID %q is not a lowercase slug", item.ID)
			}
			if _, exists := itemIDs[item.ID]; exists {
				return fmt.Errorf("homepage item ID %q is duplicated in section %q", item.ID, section.ID)
			}
			itemIDs[item.ID] = struct{}{}
			if item.URL != nil {
				if err := validateHomepageURL(*item.URL); err != nil {
					return fmt.Errorf("homepage item %q in section %q has an invalid URL: %w", item.ID, section.ID, err)
				}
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
