// Package format provides shared locale-aware display formatters.
package format

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/cairnbin/src/common/i18n"
)

// Duration formats a non-negative duration using at most two largest units.
func Duration(lang string, value time.Duration) string {
	seconds := int64(math.Ceil(math.Max(0, value.Seconds())))
	units := []struct {
		key   string
		value int64
	}{
		{"days", 86400},
		{"hours", 3600},
		{"minutes", 60},
		{"seconds", 1},
	}
	parts := make([]string, 0, 2)
	for _, unit := range units {
		count := seconds / unit.value
		if count == 0 && len(parts) == 0 && unit.key == "seconds" {
			count = 0
		}
		if count == 0 {
			continue
		}
		parts = append(parts, i18n.TranslatePlural(lang, "plurals.duration."+unit.key, int(count)))
		seconds %= unit.value
		if len(parts) == 2 {
			break
		}
	}
	if len(parts) == 0 {
		return i18n.TranslatePlural(lang, "plurals.duration.seconds", 0)
	}
	return strings.Join(parts, " ")
}

// Size formats bytes using binary units and at most one decimal place.
func Size(lang string, bytes int64) string {
	if bytes < 0 {
		bytes = 0
	}
	units := []string{"bytes", "kilobytes", "megabytes", "gigabytes", "terabytes"}
	value := float64(bytes)
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return i18n.TranslatePlural(lang, "plurals.size."+units[unit], int(bytes))
	}
	if value != math.Trunc(value) {
		value = math.Round(value*10) / 10
	}
	localizedValue := trimDecimal(value)
	if strings.Contains(" de es fr it ", " "+strings.ToLower(strings.TrimSpace(lang))+" ") {
		localizedValue = strings.ReplaceAll(localizedValue, ".", ",")
	}
	pluralCount := int(value)
	if value != float64(pluralCount) {
		pluralCount = 5
	}
	unitMessage := i18n.TranslatePlural(lang, "plurals.size."+units[unit], pluralCount)
	countText := strconv.Itoa(pluralCount)
	if strings.Contains(unitMessage, countText) {
		return strings.Replace(unitMessage, countText, localizeDigits(lang, localizedValue), 1)
	}
	return fmt.Sprintf("%s %s", localizeDigits(lang, localizedValue), unitMessage)
}

// Count formats an integer with the locale's grouping and digit conventions.
func Count(lang string, value int64) string {
	negative := value < 0
	magnitude := uint64(value)
	if negative {
		magnitude = uint64(-(value + 1)) + 1
	}
	digits := strconv.FormatUint(magnitude, 10)
	separator := ","
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "de", "it":
		separator = "."
	case "fr":
		separator = "\u202f"
	case "es":
		separator = "."
	case "ar":
		separator = "\u066c"
	}
	var grouped strings.Builder
	for index, digit := range digits {
		if index > 0 && (len(digits)-index)%3 == 0 {
			grouped.WriteString(separator)
		}
		grouped.WriteByte(byte(digit))
	}
	result := grouped.String()
	result = localizeDigits(lang, result)
	if negative {
		return "-" + result
	}
	return result
}

func localizeDigits(lang, value string) string {
	digitRunes := []rune(i18n.Translate(lang, "format.digits"))
	if len(digitRunes) != 10 {
		return value
	}
	var localized strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			localized.WriteRune(digitRunes[r-'0'])
		} else {
			localized.WriteRune(r)
		}
	}
	return localized.String()
}

func trimDecimal(value float64) string {
	return strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%.1f", value), "0"), ".")
}
