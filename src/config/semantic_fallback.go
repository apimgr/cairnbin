package config

import (
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

func validateWithLayerFallback(cfg *Config) {
	if cfg == nil || len(cfg.layerFallbacks) == 0 {
		Validate(cfg)
		return
	}
	defaults := DefaultConfig()
	for range len(cfg.layerFallbacks) + 1 {
		before := cloneConfigValues(cfg)
		Validate(cfg)
		beforeFields := configYAMLFields(before)
		afterFields := configYAMLFields(cfg)
		defaultFields := configYAMLFields(defaults)
		paths := make([]string, 0, len(beforeFields))
		for path := range beforeFields {
			paths = append(paths, path)
		}
		var changed bool
		for _, path := range paths {
			prior := beforeFields[path]
			current, present := afterFields[path]
			defaultValue, defaultPresent := defaultFields[path]
			if valuesEqual(prior, current, present) || !valuesEqual(current, defaultValue, defaultPresent) {
				continue
			}
			if path == "server.database.type" && isDatabaseDriverAlias(prior) {
				continue
			}
			source := cfg.SourceFile(path)
			if source == "" {
				continue
			}
			lower := cfg.layerFallbacks[source]
			if lower == nil {
				continue
			}
			lowerFields := configYAMLFields(lower)
			lowerValue, lowerPresent := lowerFields[path]
			if !setConfigYAMLField(reflect.ValueOf(cfg).Elem(), strings.Split(path, "."), lowerValue, lowerPresent) {
				continue
			}
			previousSource := cfg.layerSources[source][canonicalConfigKey(path)]
			if previousSource == "" {
				previousSource = lower.fieldSources[canonicalConfigKey(path)]
			}
			if previousSource != "" {
				cfg.fieldSources[canonicalConfigKey(path)] = previousSource
			} else {
				delete(cfg.fieldSources, canonicalConfigKey(path))
			}
			changed = true
		}
		if !changed {
			return
		}
	}
	Validate(cfg)
}

func cloneConfigValues(cfg *Config) *Config {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		copy := *cfg
		return &copy
	}
	copy := DefaultConfig()
	if err := decodeConfig(data, copy); err != nil {
		return cfg
	}
	copy.configPath = cfg.configPath
	copy.fieldSources = cloneStringMap(cfg.fieldSources)
	return copy
}

func configYAMLFields(cfg *Config) map[string]reflect.Value {
	fields := make(map[string]reflect.Value)
	flattenYAMLFields(reflect.ValueOf(cfg), "", fields)
	return fields
}

func flattenYAMLFields(value reflect.Value, parent string, fields map[string]reflect.Value) {
	for value.IsValid() && (value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer) {
		if value.IsNil() {
			if parent != "" {
				fields[parent] = reflect.Value{}
			}
			return
		}
		value = value.Elem()
	}
	if !value.IsValid() {
		return
	}
	switch value.Kind() {
	case reflect.Struct:
		typeOf := value.Type()
		for i := 0; i < value.NumField(); i++ {
			field := typeOf.Field(i)
			if field.PkgPath != "" {
				continue
			}
			name := strings.Split(field.Tag.Get("yaml"), ",")[0]
			if name == "-" {
				continue
			}
			if name == "" {
				name = strings.ToLower(field.Name[:1]) + field.Name[1:]
			}
			path := name
			if parent != "" {
				path = parent + "." + name
			}
			flattenYAMLFields(value.Field(i), path, fields)
		}
	case reflect.Map:
		if value.IsNil() || value.Len() == 0 {
			if parent != "" {
				fields[parent] = value
			}
			return
		}
		iter := value.MapRange()
		for iter.Next() {
			if iter.Key().Kind() != reflect.String {
				continue
			}
			path := iter.Key().String()
			if parent != "" {
				path = parent + "." + path
			}
			flattenYAMLFields(iter.Value(), path, fields)
		}
	default:
		if parent != "" {
			fields[parent] = value
		}
	}
}

func valuesEqual(left reflect.Value, right reflect.Value, rightPresent bool) bool {
	if !rightPresent || !left.IsValid() {
		return !left.IsValid() && !rightPresent
	}
	if !right.IsValid() {
		return !left.IsValid()
	}
	return reflect.DeepEqual(left.Interface(), right.Interface())
}

func isDatabaseDriverAlias(value reflect.Value) bool {
	if !value.IsValid() || value.Kind() != reflect.String {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(value.String())) {
	case "sqlite2", "sqlite3", "turso":
		return true
	default:
		return false
	}
}

func setConfigYAMLField(destination reflect.Value, path []string, source reflect.Value, sourcePresent bool) bool {
	for destination.IsValid() && destination.Kind() == reflect.Pointer {
		if destination.IsNil() {
			if !destination.CanSet() {
				return false
			}
			destination.Set(reflect.New(destination.Type().Elem()))
		}
		destination = destination.Elem()
	}
	if !destination.IsValid() || len(path) == 0 {
		return false
	}
	switch destination.Kind() {
	case reflect.Struct:
		for i := 0; i < destination.NumField(); i++ {
			field := destination.Type().Field(i)
			name := strings.Split(field.Tag.Get("yaml"), ",")[0]
			if name == "" {
				name = strings.ToLower(field.Name[:1]) + field.Name[1:]
			}
			if field.PkgPath != "" || name == "-" || name != path[0] {
				continue
			}
			if len(path) == 1 {
				return setReflectValue(destination.Field(i), source, sourcePresent)
			}
			return setConfigYAMLField(destination.Field(i), path[1:], source, sourcePresent)
		}
	case reflect.Map:
		if !destination.CanSet() || destination.Type().Key().Kind() != reflect.String {
			return false
		}
		key := reflect.ValueOf(path[0]).Convert(destination.Type().Key())
		if !sourcePresent {
			destination.SetMapIndex(key, reflect.Value{})
			return true
		}
		if destination.IsNil() {
			destination.Set(reflect.MakeMap(destination.Type()))
		}
		current := destination.MapIndex(key)
		copy := reflect.New(destination.Type().Elem()).Elem()
		if current.IsValid() {
			copy.Set(current)
		}
		if len(path) == 1 {
			if !setReflectValue(copy, source, sourcePresent) {
				return false
			}
		} else if !setConfigYAMLField(copy, path[1:], source, sourcePresent) {
			return false
		}
		destination.SetMapIndex(key, copy)
		return true
	}
	return false
}

func setReflectValue(destination, source reflect.Value, sourcePresent bool) bool {
	if !destination.CanSet() {
		return false
	}
	if !sourcePresent {
		destination.Set(reflect.Zero(destination.Type()))
		return true
	}
	if !source.IsValid() {
		destination.Set(reflect.Zero(destination.Type()))
		return true
	}
	if source.Type().AssignableTo(destination.Type()) {
		destination.Set(source)
		return true
	}
	return false
}
