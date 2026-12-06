package main

import (
	"database/sql"

	"igloo/cmd/internal/helpers"
)

// Public face of a user for resources others can see: no email, admin flag or PIN.
type userSummary struct {
	ID     int64   `json:"id"`
	Name   string  `json:"name"`
	Avatar *string `json:"avatar"`
}

func newUserSummary(id int64, name string, avatar sql.NullString) userSummary {
	return userSummary{ID: id, Name: name, Avatar: helpers.StringPtrFromNull(avatar)}
}
