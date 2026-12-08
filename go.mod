module github.com/singoesdeep/kalfa

go 1.25

// node_modules and dist are the TypeScript build; keep go ./... out of them.
ignore (
	./dist
	./node_modules
)

require gopkg.in/yaml.v3 v3.0.1
