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
	// ErrInsufficientStock indicates a stock mutation or void would drive inventory negative.
	ErrInsufficientStock = errors.New("insufficient stock")
	// ErrAlreadyVoided indicates the target stock movement was already voided.
	ErrAlreadyVoided = errors.New("stock movement already voided")
	// ErrCannotVoid indicates a compensating VOID movement cannot itself be voided.
	ErrCannotVoid = errors.New("cannot void a compensating VOID movement")
	// ErrExportNotReady indicates a background export job has not finished generating yet.
	ErrExportNotReady = errors.New("export job not ready")
	// ErrExportFailed indicates a background export job failed permanently.
	ErrExportFailed = errors.New("export job failed")
)

func isDuplicateKeyError(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062
}

func isForeignKeyError(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1452
}
