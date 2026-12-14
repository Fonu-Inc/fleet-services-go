package application

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

func findWhatsAppTemplateByName(ctx context.Context, templateProvider WhatsAppTemplateProvider, tenantID, templateName string) (domain.WhatsAppTemplate, error) {
	after := ""
	for page := 0; page < 20; page++ {
		response, err := templateProvider.ListTemplates(ctx, domain.WhatsAppTemplateListRequest{TenantID: strings.TrimSpace(tenantID), Limit: 100, After: after})
		if err != nil {
			return domain.WhatsAppTemplate{}, err
		}
		for _, template := range response.Data {
			if strings.EqualFold(strings.TrimSpace(template.Name), templateName) {
				return template, nil
			}
		}
		if response.Paging == nil {
			break
		}
		nextAfter := strings.TrimSpace(response.Paging.Cursors["after"])
		if nextAfter == "" || nextAfter == after {
			break
		}
		after = nextAfter
	}
	return domain.WhatsAppTemplate{}, ErrJobInstructionTemplateNotFound
}

func buildJobInstructionSendComponents(template domain.WhatsAppTemplate, command SendJobInstructionCommand) ([]map[string]any, error) {
	components := make([]map[string]any, 0, len(template.Components))
	for _, rawComponent := range template.Components {
		componentType := strings.ToUpper(strings.TrimSpace(stringValue(rawComponent["type"])))
		switch componentType {
		case "HEADER":
			component, err := buildJobInstructionHeaderComponent(rawComponent, command)
			if err != nil {
				return nil, err
			}
			if component != nil {
				components = append(components, component)
			}
		case "BODY":
			component, err := buildJobInstructionTextComponent("body", stringValue(rawComponent["text"]), command)
			if err != nil {
				return nil, err
			}
			if component != nil {
				components = append(components, component)
			}
		case "BUTTONS":
			buttonComponents, err := buildJobInstructionButtonComponents(rawComponent, command)
			if err != nil {
				return nil, err
			}
			components = append(components, buttonComponents...)
		}
	}
	return components, nil
}

func buildJobInstructionHeaderComponent(component map[string]any, command SendJobInstructionCommand) (map[string]any, error) {
	format := strings.ToUpper(strings.TrimSpace(stringValue(component["format"])))
	switch format {
	case "", "TEXT":
		return buildJobInstructionTextComponent("header", stringValue(component["text"]), command)
	case "IMAGE", "VIDEO", "DOCUMENT":
		return buildMediaHeaderComponent(format, command.HeaderMedia)
	default:
		return nil, nil
	}
}

func buildJobInstructionTextComponent(componentType, text string, command SendJobInstructionCommand) (map[string]any, error) {
	indices := extractPlaceholderIndices(text)
	if len(indices) == 0 {
		return nil, nil
	}
	parameters := make([]map[string]any, 0, len(indices))
	for _, index := range indices {
		value, err := jobInstructionVariableValue(index, command)
		if err != nil {
			return nil, err
		}
		parameters = append(parameters, map[string]any{
			"type": "text",
			"text": value,
		})
	}
	return map[string]any{
		"type":       componentType,
		"parameters": parameters,
	}, nil
}

func buildJobInstructionButtonComponents(component map[string]any, command SendJobInstructionCommand) ([]map[string]any, error) {
	buttons := normalizeTemplateButtons(component["buttons"])
	result := make([]map[string]any, 0, len(buttons))
	for index, button := range buttons {
		buttonType := strings.ToUpper(strings.TrimSpace(stringValue(button["type"])))
		buttonText := stringValue(button["url"])
		if buttonType == "URL" && len(extractPlaceholderIndices(buttonText)) > 0 {
			parameter, ok := findJobInstructionButtonParameter(command.ButtonParameters, index)
			if !ok {
				return nil, ErrJobInstructionButtonParameterRequired
			}
			if strings.TrimSpace(parameter.Text) == "" {
				return nil, ErrJobInstructionButtonParameterValueNeeded
			}
			result = append(result, map[string]any{
				"type":     "button",
				"sub_type": "url",
				"index":    strconv.Itoa(index),
				"parameters": []map[string]any{{
					"type": "text",
					"text": strings.TrimSpace(parameter.Text),
				}},
			})
		}
	}
	return result, nil
}

func extractPlaceholderIndices(text string) []int {
	matches := whatsAppTemplatePlaceholderPattern.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := map[int]struct{}{}
	indices := make([]int, 0, len(matches))
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		index, err := strconv.Atoi(match[1])
		if err != nil {
			continue
		}
		if _, exists := seen[index]; exists {
			continue
		}
		seen[index] = struct{}{}
		indices = append(indices, index)
	}
	sort.Ints(indices)
	return indices
}

func jobInstructionVariableValue(index int, command SendJobInstructionCommand) (string, error) {
	switch index {
	case 1:
		if strings.TrimSpace(command.DriverName) == "" {
			return "", ErrJobInstructionDriverNameRequired
		}
		return strings.TrimSpace(command.DriverName), nil
	case 2:
		if strings.TrimSpace(command.JobReference) == "" {
			return "", ErrJobInstructionReferenceRequired
		}
		return strings.TrimSpace(command.JobReference), nil
	case 3:
		if strings.TrimSpace(command.PickupLocation) == "" {
			return "", ErrJobInstructionPickupLocationRequired
		}
		return strings.TrimSpace(command.PickupLocation), nil
	case 4:
		if strings.TrimSpace(command.DeliveryLocation) == "" {
			return "", ErrJobInstructionDeliveryLocationRequired
		}
		return strings.TrimSpace(command.DeliveryLocation), nil
	case 5:
		if strings.TrimSpace(command.CargoDescription) == "" {
			return "", ErrJobInstructionCargoDescriptionRequired
		}
		return strings.TrimSpace(command.CargoDescription), nil
	case 6:
		if strings.TrimSpace(command.Priority) == "" {
			return "", ErrJobInstructionPriorityRequired
		}
		return strings.TrimSpace(command.Priority), nil
	default:
		return "", fmt.Errorf("unsupported job instruction placeholder {{%d}}", index)
	}
}

func normalizeTemplateButtons(raw any) []map[string]any {
	switch typed := raw.(type) {
	case []map[string]any:
		return typed
	case []any:
		result := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			button, ok := item.(map[string]any)
			if ok {
				result = append(result, button)
			}
		}
		return result
	default:
		return nil
	}
}

func findJobInstructionButtonParameter(parameters []JobInstructionButtonParameter, index int) (JobInstructionButtonParameter, bool) {
	for _, parameter := range parameters {
		if parameter.Index == index {
			return parameter, true
		}
	}
	return JobInstructionButtonParameter{}, false
}

func stringValue(value any) string {
	stringValue, ok := value.(string)
	if ok {
		return stringValue
	}
	return ""
}

func buildJobInstructionContent(command SendJobInstructionCommand, templateName, language string) string {
	payload, err := json.Marshal(map[string]any{
		"kind":              "job_instruction",
		"template_name":     templateName,
		"language":          language,
		"driver_name":       strings.TrimSpace(command.DriverName),
		"job_reference":     strings.TrimSpace(command.JobReference),
		"pickup_location":   strings.TrimSpace(command.PickupLocation),
		"delivery_location": strings.TrimSpace(command.DeliveryLocation),
		"cargo_description": strings.TrimSpace(command.CargoDescription),
		"priority":          strings.TrimSpace(command.Priority),
	})
	if err != nil {
		return "job_instruction"
	}
	return string(payload)
}

func buildMediaHeaderComponent(format string, media *JobInstructionHeaderMedia) (map[string]any, error) {
	if media == nil {
		return nil, ErrJobInstructionHeaderMediaRequired
	}
	if !strings.EqualFold(strings.TrimSpace(media.Type), format) {
		return nil, ErrJobInstructionHeaderMediaTypeMismatch
	}
	mediaPayload := map[string]any{}
	if strings.TrimSpace(media.Link) != "" {
		mediaPayload["link"] = strings.TrimSpace(media.Link)
	} else if strings.TrimSpace(media.ID) != "" {
		mediaPayload["id"] = strings.TrimSpace(media.ID)
	} else {
		return nil, ErrJobInstructionHeaderMediaValueRequired
	}
	if format == "DOCUMENT" && strings.TrimSpace(media.Filename) != "" {
		mediaPayload["filename"] = strings.TrimSpace(media.Filename)
	}
	parameterType := strings.ToLower(format)
	return map[string]any{
		"type": "header",
		"parameters": []map[string]any{{
			"type":        parameterType,
			parameterType: mediaPayload,
		}},
	}, nil
}
