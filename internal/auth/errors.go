package auth

import "errors"

var (
	ErrEmailTaken   = errors.New("auth: email already taken")
	ErrUserNotFound = errors.New("auth: user not found")
)
