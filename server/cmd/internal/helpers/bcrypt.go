package helpers

import (
	"errors"

	"golang.org/x/crypto/bcrypt"
)

// bcrypt ignores bytes past its limit, so longer passwords are rejected instead.
const USER_PASSWORD_MAX_BYTES = 72

func HashPassword(password string) (string, error) {
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}

	return string(hashedPassword), nil
}

func PasswordMatches(plainText, password string) (bool, error) {
	passwordBytes := len(plainText)
	if passwordBytes > USER_PASSWORD_MAX_BYTES {
		return false, nil
	}

	err := bcrypt.CompareHashAndPassword([]byte(password), []byte(plainText))
	if err != nil {
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			return false, nil
		}
		return false, err
	}

	return true, nil
}
