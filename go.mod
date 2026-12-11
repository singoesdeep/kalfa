module github.com/singoesdeep/kalfa

go 1.25

// node_modules and dist are the TypeScript build; keep go ./... out of them.
ignore (
	./dist
	./node_modules
)

require (
	github.com/spf13/cobra v1.10.2
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/spf13/pflag v1.0.9 // indirect
)
