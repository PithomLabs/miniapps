package main

import "errors"

// errInvalidInput rejects empty request identity or blob refs.
var errInvalidInput = errors.New("golden-summarizer: id and blob_ref required")
