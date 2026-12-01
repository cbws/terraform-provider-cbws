package cbws

import (
	"fmt"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

type TerraformResourceData interface {
	HasChange(string) bool
	GetOkExists(string) (interface{}, bool)
	GetOk(string) (interface{}, bool)
	Get(string) interface{}
	Set(string, interface{}) error
	SetId(string)
	Id() string
}

// getProject reads the "project" field from the given resource data and falls
// back to the provider's value if not given. If the provider's value is not
// given, an error is returned.
func getProject(d TerraformResourceData, config *Config) (string, error) {
	return getProjectFromSchema("project", d, config)
}

func getProjectFromSchema(projectSchemaField string, d TerraformResourceData, config *Config) (string, error) {
	res, ok := d.GetOk(projectSchemaField)
	if ok && projectSchemaField != "" {
		return res.(string), nil
	}
	if config.Project != "" {
		return config.Project, nil
	}
	return "", fmt.Errorf("%s: required field is not set", projectSchemaField)
}

// getOrganization reads the "organization" field from the given resource data and falls
// back to the provider's value if not given. If the provider's value is not
// given, an error is returned.
func getOrganization(d TerraformResourceData, config *Config) (string, error) {
	return getOrganizationFromSchema("organization", d, config)
}

func getOrganizationFromSchema(organizationSchemaField string, d TerraformResourceData, config *Config) (string, error) {
	res, ok := d.GetOk(organizationSchemaField)
	if ok && organizationSchemaField != "" {
		return res.(string), nil
	}
	if config.Organization != "" {
		return config.Organization, nil
	}
	return "", fmt.Errorf("%s: required field is not set", organizationSchemaField)
}

// getRegion reads the "region" field from the given resource data and falls
// back to the provider's value if not given. If the provider's value is not
// given either, an error is returned.
//
// A region cannot be defaulted to anything sensible by the provider: it is part
// of the resource name of everything regional, so guessing one would create the
// resource somewhere the configuration never named.
func getRegion(d TerraformResourceData, config *Config) (string, error) {
	return getRegionFromSchema("region", d, config)
}

func getRegionFromSchema(regionSchemaField string, d TerraformResourceData, config *Config) (string, error) {
	res, ok := d.GetOk(regionSchemaField)
	if ok && regionSchemaField != "" {
		return res.(string), nil
	}
	if config.Region != "" {
		return config.Region, nil
	}
	return "", fmt.Errorf("%s: required field is not set", regionSchemaField)
}

func mergeResourceMaps(ms ...map[string]*schema.Resource) (map[string]*schema.Resource, error) {
	merged := make(map[string]*schema.Resource)
	duplicates := []string{}

	for _, m := range ms {
		for k, v := range m {
			if _, ok := merged[k]; ok {
				duplicates = append(duplicates, k)
			}

			merged[k] = v
		}
	}

	var err error
	if len(duplicates) > 0 {
		err = fmt.Errorf("saw duplicates in mergeResourceMaps: %v", duplicates)
	}

	return merged, err
}
