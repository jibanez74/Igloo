//go:build !pprofdebug

package main

import "github.com/go-chi/chi/v5"

func (app *Application) registerPprof(r chi.Router) {}
