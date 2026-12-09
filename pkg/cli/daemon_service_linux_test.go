package cli

func serviceFileForTest(name, exe string, args []string) string {
	return unitText(name, exe, args, "/usr/bin:/opt/100%")
}

var serviceFileWantsForTest = []string{
	`ExecStart="/opt/my tools/mole" "daemon" "--config" "/home/a b/\"c\"&<$$x>.json"`,
	`Environment="PATH=/usr/bin:/opt/100%%"`,
}
