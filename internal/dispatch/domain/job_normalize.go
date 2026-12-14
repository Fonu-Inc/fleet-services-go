package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

func (j *Job) appendTimeline(entry JobTimelineEntry) {
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("timeline-%d", time.Now().UnixNano())
	}
	j.Timeline = append(j.Timeline, entry)
}

func normalizeStop(stop JobStop) JobStop {
	return JobStop{
		Address:      strings.TrimSpace(stop.Address),
		ContactName:  strings.TrimSpace(stop.ContactName),
		ContactPhone: strings.TrimSpace(stop.ContactPhone),
		Latitude:     stop.Latitude,
		Longitude:    stop.Longitude,
		Notes:        strings.TrimSpace(stop.Notes),
		CompanyName:  strings.TrimSpace(stop.CompanyName),
		Date:         strings.TrimSpace(stop.Date),
		TimeFrom:     strings.TrimSpace(stop.TimeFrom),
		TimeTo:       strings.TrimSpace(stop.TimeTo),
		Kind:         normalizeStopKind(stop.Kind),
		Group:        strings.TrimSpace(stop.Group),
	}
}

// normalizeStopKind keeps only the kinds routing understands; anything else is a plain stop.
func normalizeStopKind(kind string) string {
	switch kind = strings.ToLower(strings.TrimSpace(kind)); kind {
	case StopKindPickup, StopKindDelivery:
		return kind
	}
	return ""
}

func normalizeCargoDetails(details JobCargoDetails) JobCargoDetails {
	details.Category = strings.TrimSpace(details.Category)
	details.Unit = strings.TrimSpace(details.Unit)
	details.SpecialHandling = normalizeTextList(details.SpecialHandling)
	details.Equipment = normalizeTextList(details.Equipment)
	if details.Dimensions != nil && *details.Dimensions == (JobDimensions{}) {
		details.Dimensions = nil
	}
	return details
}

func validateCargoDetails(details JobCargoDetails) error {
	if details.PackagesCount < 0 || details.ValueNgn < 0 {
		return errors.New("packages and cargo value cannot be negative")
	}
	if d := details.Dimensions; d != nil && (d.LengthCm < 0 || d.WidthCm < 0 || d.HeightCm < 0) {
		return errors.New("dimensions cannot be negative")
	}
	return nil
}

func normalizeTextList(values []string) []string {
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	return cleaned
}

func normalizeStops(stops []JobStop) []JobStop {
	if len(stops) == 0 {
		return nil
	}
	normalized := make([]JobStop, 0, len(stops))
	for _, stop := range stops {
		if strings.TrimSpace(stop.Address) == "" && stop.Latitude == nil && stop.Longitude == nil {
			continue
		}
		normalized = append(normalized, normalizeStop(stop))
	}
	if len(normalized) == 0 {
		return nil
	}
	return normalized
}

func normalizeOptionalTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	normalized := value.UTC()
	return &normalized
}

// normalizeOptionalText keeps a blank value absent rather than an empty string.
func normalizeOptionalText(value *string) *string {
	if value == nil {
		return nil
	}
	normalized := strings.TrimSpace(*value)
	if normalized == "" {
		return nil
	}
	return &normalized
}

func validateTimeWindow(window JobTimeWindow) error {
	if window.PickupStart != nil && window.PickupEnd != nil && window.PickupStart.After(*window.PickupEnd) {
		return errors.New("pickup_start must be before pickup_end")
	}
	if window.DropoffStart != nil && window.DropoffEnd != nil && window.DropoffStart.After(*window.DropoffEnd) {
		return errors.New("dropoff_start must be before dropoff_end")
	}
	return nil
}
