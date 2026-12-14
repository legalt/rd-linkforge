package auth

import "errors"

var (
	ErrInvalidEmail       = errors.New("auth: invalid email")
	ErrInvalidPassword    = errors.New("auth: invalid password")
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	ErrInvalidToken       = errors.New("auth: invalid token")
	ErrInvalidTokenConfig = errors.New("auth: invalid token configuration")
	ErrEmailTaken         = errors.New("auth: email already taken")
	ErrUserNotFound       = errors.New("auth: user not found")
)
