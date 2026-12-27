package main

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"igloo/cmd/internal/helpers"
)

const (
	userNameMaxLength  = 100
	userEmailMaxLength = 255
)

const (
	userNotFoundMessage    = "user not found"
	isAdminRequiredMessage = "is_admin is required"

	// How SQLite words a unique-index collision; detects a taken email.
	uniqueConstraintErrorFragment = "UNIQUE constraint"
)

func validateUserField(label, value string, maxLength int) error {
	if value == "" {
		return errors.New(label + " is required")
	}
	length := utf8.RuneCountInString(value)
	if length > maxLength {
		return fmt.Errorf("%s must be %d characters or less", label, maxLength)
	}
	return nil
}

// Trims name and email in place. A missing is_admin must not read as false:
// that would demote another admin.
func validateAdminUserFields(name, email *string, isAdmin *bool) error {
	*name = strings.TrimSpace(*name)
	*email = strings.TrimSpace(*email)
	err := validateUserField("name", *name, userNameMaxLength)
	if err != nil {
		return err
	}
	err = validateUserField("email", *email, userEmailMaxLength)
	if err != nil {
		return err
	}
	if isAdmin == nil {
		return errors.New(isAdminRequiredMessage)
	}
	return nil
}

func validatePassword(password, label string) error {
	passwordLength := utf8.RuneCountInString(password)
	if passwordLength < 9 {
		return fmt.Errorf("%s must be at least 9 characters", label)
	}
	passwordBytes := len(password)
	if passwordBytes > helpers.USER_PASSWORD_MAX_BYTES {
		return fmt.Errorf("%s must be at most %d UTF-8 bytes", label, helpers.USER_PASSWORD_MAX_BYTES)
	}
	return nil
}
