package genericerror

import (
	"fmt"
	"reflect"
	"strings"
)

var (
	ErrImutableField    = fmt.Errorf("attempted to update an immutable field")
	ErrAccessRevoked    = fmt.Errorf("access has been revoked")
	ErrAccessPending    = fmt.Errorf("access is pending approval")
	ErrPermissionDenied = fmt.Errorf("permission denied")
)

func ErrRequired(field string) error {
	return fmt.Errorf("%s is required", field)
}

func ValidateRequired(fields map[string]any) error {
	for name, value := range fields {
		if value == nil {
			return ErrRequired(name)
		}

		v := reflect.ValueOf(value)

		switch v.Kind() {
		case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
			if v.IsNil() {
				return ErrRequired(name)
			}
		}

		if strings.TrimSpace(fmt.Sprint(value)) == "" {
			return ErrRequired(name)
		}
	}

	return nil
}
