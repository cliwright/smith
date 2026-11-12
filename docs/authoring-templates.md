# Author a project template

A template is a jig directory that Smith can render into a new project.
Templates are data: directories of `text/template` files plus a `jig.json`
manifest. There are no hooks and no code execution — rendering walks the
tree, renders file and directory names and text contents, and copies
binary files verbatim.

The quickest way to start one is `jig new <language>/<flavor>/<kind>`,
which scaffolds the layout below under your templates directory.

## Where templates live

In a templates directory, templates sit at `<language>/<flavor>/<kind>/v<N>`:

```text
templates/
├── python/std/lib/v1/
│   └── {{.PROJECT_NAME}}/
│       ├── jig.json
│       ├── smith.yml
│       ├── src/ …
│       └── tests/ …
├── docker/compose/image/v1/
└── smith/std/type/v1/
```

The `v<N>` directory is the version `smith new --version N` selects; with
no `--version`, the latest (highest N) renders.

## The manifest

`jig.json` declares the variables the template prompts for:

```json
{
  "version": 1,
  "variables": {
    "PROJECT_NAME": {
      "default": "my-project",
      "prompt": "Project name",
      "pattern": "^[a-z][a-z0-9-]*$"
    }
  }
}
```

- `PROJECT_NAME` is reserved and mandatory: the skeleton's top-level
  directory is named by a template expression over it, and the rendered
  output takes its name from the rendered value.
- `default` is required; an empty interactive answer keeps the default.
- `prompt` is the label shown when prompting (defaults to the variable
  name).
- `pattern` is an optional RE2 the final value must match.

Rendering is strict: referencing an undeclared variable anywhere (file
names or contents) is a hard error, and so is a value that violates its
pattern.

## The contract with Smith

1. **Rendering must produce a directory with a `smith.yml`.** Smith checks
   nothing else; the manifest inside the template should carry a valid
   `version`, `name` (typically `{{.PROJECT_NAME}}`), and `type` ref.
   Keep the name pattern `^[a-z][a-z0-9-]*$` — underscores will not
   validate.
2. **Type refs in the shipped `smith.yml` use `@N`**
   (`python/astral/lib@1`), while the type's registry path is `…/v1/`.
3. **Flavor is part of the template's name**, not a choice inside it:
   `docker/compose/image` and `docker/bake/image` are separate templates.
   jig has no conditional pruning — if two flavors differ, they are two
   templates.

## Test locally

Render straight from the template directory:

```sh
jig render --template path/to/templates/python/std/lib --output /tmp/out
```

or through Smith by pointing a local registry at your templates directory:

```yaml
registries:
  - name: dev
    types:     { path: types }
    templates: { path: /absolute/path/to/templates }
```

```sh
smith new python/std/lib
```

`smith new` renders from the first registry that provides the template, so
listing your dev registry first shadows the published one while you work.

## Publish

Templates ship inside ingots: a type whose source directory contains a
`template/` tree packs it into the ingot at `smith smelt` time, and
`smith new` renders the packaged, sidecar-verified bytes — falling back
to your unsmelted source `template/` tree only when no ingot exists yet.
Keep iterating against the local templates directory as above (it wins
over the ingot), and smelt when the template is ready to ship.
