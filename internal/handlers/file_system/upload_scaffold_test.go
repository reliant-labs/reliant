package file_system_test

import (
	"log/slog"

	"github.com/reliant-labs/reliant/internal/config"
	file_system "github.com/reliant-labs/reliant/internal/handlers/file_system"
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
