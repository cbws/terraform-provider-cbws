package cloudbear

import (
	"fmt"
	"github.com/hashicorp/terraform-plugin-sdk/helper/schema"
	"regexp"
)

const (
	ProjectRegex = "(?:(?:[-a-z0-9]{1,63}\\.)*(?:[a-z](?:[-a-z0-9]{0,61}[a-z0-9])?):)?(?:[0-9]{1,19}|(?:[a-z0-9](?:[-a-z0-9]{0,61}[a-z0-9])?))"
	NameRegex    = "(?:(?:[-a-z0-9]{1,63}\\.)*(?:[a-z](?:[-a-z0-9]{0,61}[a-z0-9])?):)?(?:[0-9]{1,19}|(?:[a-z0-9](?:[-a-z0-9]{0,61}[a-z0-9])?))"
)

func validateProjectName() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !regexp.MustCompile("^" + ProjectRegex + "$").MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q project name must be 6 to 30 with lowercase letters, digits, hyphens and start with a letter. Trailing hyphens are prohibited", value))
		}
		return
	}
}

func validateName() schema.SchemaValidateFunc {
	return func(v interface{}, k string) (ws []string, errors []error) {
		value := v.(string)

		if !regexp.MustCompile("^" + NameRegex + "$").MatchString(value) {
			errors = append(errors, fmt.Errorf(
				"%q name must be 6 to 30 with lowercase letters, digits, hyphens and start with a letter. Trailing hyphens are prohibited", value))
		}
		return
	}
}
