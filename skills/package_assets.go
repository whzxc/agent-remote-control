package skills

import "embed"

//go:embed arc-setup/SKILL.md arc-setup/playbooks/*.md
var PackageAssets embed.FS
