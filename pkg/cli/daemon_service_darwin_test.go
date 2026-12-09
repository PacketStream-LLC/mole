package cli

func serviceFileForTest(name, exe string, args []string) string {
	return agentText(name, exe, args, "/usr/bin", "/Users/a", "/Users/a/Library/Logs/mole.log")
}

var serviceFileWantsForTest = []string{
	"<string>stream.packet.mole.daemon</string>",
	"<string>/opt/my tools/mole</string>",
	`<string>/home/a b/&#34;c&#34;&amp;&lt;$x&gt;.json</string>`,
}
