// Package game holds a title's identity: its key and the listeners it owns.
package game

// Info identifies a title and the ports only it binds. Shared services such as
// the demangler own their ports and are requested through title.Services.
type Info struct {
	// Key names the title in REI_NATION_GAMES, logs (`game`) and per-title storage.
	Key string
	// Name and Platform are the README's display name and platform, used by
	// the public stats document.
	Name, Platform string
	TCPPort        uint16
	AuxTCP         []uint16
	UDP            []uint16
}

// Ports lists every TCP port the title binds, the main listener first.
func (i Info) Ports() []uint16 {
	return append([]uint16{i.TCPPort}, i.AuxTCP...)
}
