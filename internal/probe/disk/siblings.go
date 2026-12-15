package disk

import (
	"fmt"
	"strings"

	"github.com/wslkit/wslkit/internal/env"
	"github.com/wslkit/wslkit/internal/probe"
	"github.com/wslkit/wslkit/internal/wslver"
)

// ---------------------------------------------------------------- DSK007

// UnregisterSiblings flags rootfs\ and temp\ folders beside a WSL 2 disk on a
// WSL that deletes them when the distribution is unregistered.
//
// Before 3.1.0, wsl --unregister of any WSL 2 distribution also asks for
// WSL 1's directories beside the registration to be cleaned up, and so
// deletes <BasePath>\rootfs and <BasePath>\temp with whatever is in them
// (microsoft/WSL#42208). A distribution WSL created never has them; one
// imported in place into a folder that already held them does. Measured on
// 3.0.5 (#146): both went, through wslkit disk trash too until it learned to
// move them aside.
type UnregisterSiblings struct{}

func (UnregisterSiblings) base() probe.Base {
	return probe.Base{PID: "DSK007", PTitle: "Folders beside a disk that unregistering deletes", PMilestone: "M2", PNeeds: []string{"DSK002"}}
}
func (p UnregisterSiblings) ID() string        { return p.base().ID() }
func (p UnregisterSiblings) Title() string     { return p.base().Title() }
func (p UnregisterSiblings) Milestone() string { return p.base().Milestone() }
func (p UnregisterSiblings) Needs() []string   { return p.base().Needs() }

// unregisterKeepsSiblings is the first WSL that leaves them alone.
var unregisterKeepsSiblings = wslver.MustParse("3.1.0")

func (p UnregisterSiblings) Run(e *env.Env) probe.Result {
	b := p.base()
	var lines, names []string
	for _, d := range e.DistroList() {
		v := d.Vhd
		if d.Version != 2 || (!v.OK() && !v.NeedsElevation()) || len(v.Value.UnregisterSiblings) == 0 {
			continue
		}
		// Split by hand: the path is a Windows one, and this runs on Linux too.
		dir := v.Value.Path
		if i := strings.LastIndexAny(dir, `\/`); i >= 0 {
			dir = dir[:i]
		}
		var folders []string
		for _, n := range v.Value.UnregisterSiblings {
			folders = append(folders, dir+`\`+n+`\`)
		}
		lines = append(lines, fmt.Sprintf("%s: %s", d.Name, strings.Join(folders, " and ")))
		names = append(names, d.Name)
	}
	if len(names) == 0 {
		return b.Res(probe.OK, 0.3, `No rootfs\ or temp\ folder beside any WSL 2 disk`)
	}

	ver := e.Runtime.Version.Value
	if e.Runtime.Version.OK() {
		if rt, err := wslver.Parse(ver); err == nil && rt.AtLeast(unregisterKeepsSiblings) {
			r := b.Res(probe.OK, 0.3, fmt.Sprintf(`rootfs\ or temp\ beside the disk of %s; WSL %s leaves them alone on unregister (fixed in 3.1.0)`, strings.Join(names, ", "), ver))
			r.Detail = strings.Join(lines, "\n")
			return r
		}
	}
	if ver == "" {
		ver = "this WSL"
	} else {
		ver = "WSL " + ver
	}
	r := b.Res(probe.Warn, 0.6, fmt.Sprintf(`wsl --unregister of %s would also delete the rootfs\ or temp\ folder beside its disk`, strings.Join(names, ", ")))
	why := fmt.Sprintf(`Before 3.1.0, unregistering a WSL 2 distribution also deletes rootfs\ and temp\ in the folder that holds its disk, with everything in them (microsoft/WSL#42208). A distribution imported in place into a folder that already held them is where this bites. %s is older than 3.1.0, or its version could not be read.`, ver)
	r.Detail = strings.Join(append(lines, why), "\n")
	r.FixHint = `unregister with wslkit disk trash <name>, which moves them aside for it and back; or move the folders somewhere else first; or update to WSL 3.1.0 or later (wsl --update --pre-release while 3.1.0 is a pre-release)`
	r.Refs = []string{"https://github.com/microsoft/WSL/pull/42208"}
	return r
}
