package config

import "fmt"

const DefaultBranchConcurrency = 3

func validateBranchConcurrency(value int) error {
	if value < 1 || int64(value) > 9007199254740991 {
		return fmt.Errorf("maxBranchConcurrency 必须是大于零的安全整数")
	}
	return nil
}
