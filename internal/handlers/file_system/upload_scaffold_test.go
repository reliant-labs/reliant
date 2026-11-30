package file_system_test

import (
	"log/slog"

	file_system "github.com/reliant-labs/reliant/internal/handlers/file_system"
	"github.com/reliant-labs/reliant/pkg/config"
)

func uploadScaffoldDeps() file_system.Deps {
	return file_system.Deps{
		Logger:    slog.Default(),
		Config:    config.Defaults(),
		Router:    &file_system.MockRouter{},
		Repo:      &file_system.MockRepository{},
		Placement: previewNoProjectRepo{},
	}
}
