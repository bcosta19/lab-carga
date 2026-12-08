// Package labcarga guarda os arquivos distribuídos no binário.
package labcarga

import "embed"

//go:embed all:web/dist
var Web embed.FS

//go:embed runtime
var Runtime embed.FS

// Changelog contém as notas de versão distribuídas com o binário.
//
//go:embed CHANGELOG.md
var Changelog string
