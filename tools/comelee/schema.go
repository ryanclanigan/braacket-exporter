// Package comelee shares the doubles schema with the historical importer.
package comelee

import _ "embed"

//go:embed doubles.sql
var DoublesSchema string
