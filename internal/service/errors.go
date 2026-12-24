package service

import (
	"errors"

	"github.com/go-sql-driver/mysql"
)

var (
	// ErrUnauthorized indicates missing, expired, or invalid authentication credentials.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrForbidden indicates the authenticated actor lacks the required role.
	ErrForbidden = errors.New("forbidden")
	// ErrNotFound indicates the requested record does not exist.
	ErrNotFound = errors.New("not found")
	// ErrConflict indicates a uniqueness or state conflict (e.g., duplicate email).
	ErrConflict = errors.New("conflict")
	// ErrValidation indicates malformed or out-of-range user input.
	ErrValidation = errors.New("validation failed")
	// ErrLastAdmin prevents removing or deactivating the last active administrator.
	ErrLastAdmin = errors.New("cannot demote or deactivate the last active admin")
	// ErrSelfDeactivate prevents an administrator from deactivating their own account.
	ErrSelfDeactivate = errors.New("cannot deactivate your own account")
)

func isDuplicateKeyError(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062
}

func isForeignKeyError(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1452
}
