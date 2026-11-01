// Package settingsfields converts settings sections to and from flat fields, one per setting, the form
// they take as rows of platform_settings. The field names come from each section's json tags, so no
// section needs its own mapping code.
package settingsfields

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// How a Field's Value is written. A string is the plain text; anything else is its JSON form, which for
// a list means text such as ["en","km"].
const (
	TypeString  = "string"
	TypeNumber  = "number"
	TypeBoolean = "boolean"
	TypeJSON    = "json"
)

// Field is one stored setting.
type Field struct {
	Section string
	Name    string
	Value   string
	Type    string
}

// Encode splits one section into fields, sorted by name. A value that encodes to null, or that omitempty
// leaves out, gets no field and reads back as its zero value.
func Encode(section string, value any) ([]Field, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("failed to encode settings section %s: %w", section, err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &document); err != nil {
		return nil, fmt.Errorf("settings section %s is not an object: %w", section, err)
	}
	fields := make([]Field, 0, len(document))
	for _, name := range slices.Sorted(maps.Keys(document)) {
		field, ok, err := fieldFromJSON(section, name, document[name])
		if err != nil {
			return nil, err
		}
		if ok {
			fields = append(fields, field)
		}
	}
	return fields, nil
}

// fieldFromJSON builds one field from its JSON value. ok is false for null.
func fieldFromJSON(section string, name string, raw json.RawMessage) (field Field, ok bool, err error) {
	field = Field{Section: section, Name: name, Value: string(raw)}
	switch raw[0] {
	case 'n':
		return Field{}, false, nil
	case '"':
		field.Type = TypeString
		if err := json.Unmarshal(raw, &field.Value); err != nil {
			return Field{}, false, fmt.Errorf("failed to read setting %s.%s: %w", section, name, err)
		}
	case 't', 'f':
		field.Type = TypeBoolean
	case '[', '{':
		field.Type = TypeJSON
	default:
		field.Type = TypeNumber
	}
	return field, true, nil
}

// Decode fills target from a section's fields. Its errors name the field but never the value, which may
// be a credential.
func Decode(section string, fields []Field, target any) error {
	document := make(map[string]json.RawMessage, len(fields))
	for _, field := range fields {
		raw, err := field.jsonValue()
		if err != nil {
			return err
		}
		document[field.Name] = raw
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return fmt.Errorf("failed to read settings section %s: %w", section, err)
	}
	if err := json.Unmarshal(encoded, target); err != nil {
		return fmt.Errorf("settings section %s holds a value of the wrong type: %w", section, err)
	}
	return nil
}

// GroupBySection sorts fields into their sections.
func GroupBySection(fields []Field) map[string][]Field {
	bySection := make(map[string][]Field)
	for _, field := range fields {
		bySection[field.Section] = append(bySection[field.Section], field)
	}
	return bySection
}

func (f Field) jsonValue() (json.RawMessage, error) {
	if f.Type == TypeString {
		raw, err := json.Marshal(f.Value)
		if err != nil {
			return nil, fmt.Errorf("failed to read setting %s.%s: %w", f.Section, f.Name, err)
		}
		return raw, nil
	}
	if !json.Valid([]byte(f.Value)) {
		return nil, fmt.Errorf("setting %s.%s is not a valid %s value", f.Section, f.Name, f.Type)
	}
	return json.RawMessage(f.Value), nil
}
