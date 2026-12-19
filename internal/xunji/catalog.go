package xunji

import (
	"context"
	_ "embed"
	"strings"
)

const movementCatalogSource = "https://github.com/Foveluy/Xunji-movements"
const movementCatalogRevision = "61064231da4bf9fcb37d2e23b29737271c0ab921"

//go:embed data/official_movement_names.txt
var movementCatalogText string

var movementNames = strings.Split(strings.TrimSuffix(movementCatalogText, "\n"), "\n")

func (s *service) movements(_ context.Context, _ string, _ object) (any, error) {
	return object{
		"names":           movementNames,
		"total":           len(movementNames),
		"source":          movementCatalogSource,
		"source_revision": movementCatalogRevision,
	}, nil
}
