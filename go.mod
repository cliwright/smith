module github.com/cliwright/smith

go 1.25.4

require (
	github.com/bmatcuk/doublestar/v4 v4.10.7
	github.com/cliwright/jig v0.0.0-00010101000000-000000000000
	github.com/dlclark/regexp2 v1.11.5
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3
	github.com/spf13/cobra v1.10.2
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/spf13/pflag v1.0.9 // indirect
	golang.org/x/text v0.14.0 // indirect
)

replace github.com/cliwright/jig => ../jig
