#!/bin/sh
# Print the license notices of everything compiled into a build of each PACKAGE:
# the Go standard library and every module the packages depend on. The packages
# must belong to one module.
#
# Usage: GOOS=linux GOARCH=amd64 scripts/third-party-licenses.sh PACKAGE...
#
# GOOS and GOARCH select the dependency set, which differs by platform. The
# module files are read from the Go module cache or local module directories.
# Run `go mod download` (or any build) first to populate the cache. A dependency
# with no license file is an error: a release archive must not ship without its
# notice.
set -eu

first=${1:?usage: third-party-licenses.sh PACKAGE...}
main=$(go list -f '{{.Module.Path}}' "$first")
tab=$(printf '\t')

section() {
	printf '%s\n%s\n%s\n\n' \
		'================================================================================' \
		"$1" \
		'================================================================================'
	cat "$2"
	printf '\n\n'
}

printf '%s\n\n' "agy-reader includes the following software. Each section gives a component
and one of the license files it is distributed with."

goroot=$(go env GOROOT)
for file in "$goroot/LICENSE" "$goroot/PATENTS"; do
	[ -f "$file" ] || { echo "third-party-licenses: missing $file" >&2; exit 1; }
	section "Go standard library ($(go env GOVERSION)): $(basename "$file")" "$file"
done

# Not piped into sort: a pipeline's status is its last command's, which would
# hide a failing go list and print a notice list missing every module.
deps=$(go list -deps -f "{{with .Module}}{{.Path}}${tab}{{.Version}}${tab}{{.Dir}}{{end}}" "$@")
modules=$(printf '%s\n' "$deps" | sort -u)
[ -n "$modules" ] || { echo "third-party-licenses: no modules found for $*" >&2; exit 1; }

# Split the tabs explicitly so an empty workspace module version keeps its field.
printf '%s\n' "$modules" | while IFS= read -r module; do
	path=${module%%"$tab"*}
	[ "$path" = "$main" ] && continue
	version_and_dir=${module#*"$tab"}
	version=${version_and_dir%%"$tab"*}
	dir=${version_and_dir#*"$tab"}
	name=$path${version:+ $version}
	[ -d "$dir" ] || { echo "third-party-licenses: $name is not in the module cache" >&2; exit 1; }
	found=0
	for file in "$dir"/LICENSE* "$dir"/LICENCE* "$dir"/COPYING* "$dir"/NOTICE* "$dir"/PATENTS*; do
		[ -f "$file" ] || continue
		found=1
		section "$name: $(basename "$file")" "$file"
	done
	[ "$found" = 1 ] || { echo "third-party-licenses: no license file for $name in $dir" >&2; exit 1; }
done
