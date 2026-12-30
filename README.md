![image](https://github.com/jctanner/lax/assets/1869705/a8d0c3ca-22f8-470a-b50e-79d7a9ed58e9)

LAX is a sleek and efficient CLI tool designed to replace Ansible-Galaxy. It simplifies and accelerates your workflow, making it easier to manage your Ansible roles and collections.

## Features

- **Simplicity**: Easy to host and to install collections&roles
- **Speed**: Aims to be faster in every way possible
- **Efficiency**: No need for a heavy CRUD app to host content

## Install collections and standalone roles

Use a local LAX repository directory or its HTTP(S) URL with `--server`.
The default is the current directory. For example, save this as
`requirements.yml`.

```yaml
collections:
  - acme.app
  - name: acme.lib
    version: ">=1.0.0,<2.0.0"
roles:
  - name: acme.web
    version: "1.0.0"
  - acme.database
```

Install both sections or select just one.

```sh
lax install --server ./repo -r requirements.yml
lax collection install --server ./repo -r requirements.yml
lax role install --server ./repo -r requirements.yml
```

Both individual commands also accept multiple names with optional constraints.

```sh
lax collection install --server ./repo acme.app 'acme.lib:>=1.0.0,<2.0.0'
lax role install --server ./repo acme.web:1.0.0 acme.database
```

The SAT solver applies all constraints within each section together. It
prefers the newest compatible versions in request order, then considers
transitive dependencies. Roles and collections have separate namespaces,
so the same name can have different versions in each. LAX resolves both
sections before downloading artifacts. A conflict stops the entire install.
All packages are verified and extracted before installed files change.

Use one YAML document. Entries can be names or mappings with `name`, optional
`version`, and optional `type: galaxy`. For standalone roles, a top-level
list and `src: namespace.role` are also accepted. Use semantic versions
such as `1.2.3`. Git sources, arbitrary tags, role aliases, per-entry servers,
and dependencies between the two content types are unsupported.

## Lock and install offline

From the directory containing `requirements.yml`, resolve both sections
and prepare a disconnected install.

```sh
lax lock --server https://repo.example.org/ansible --prefetch
lax cache verify --lockfile lax.lock
lax sync --locked --offline --dest ./vendor
```

Commit `requirements.yml` and `lax.lock` together. The versioned JSON lock
records the repository, requested constraints, exact versions, transitive
dependencies and archive SHA-256 values. It contains no timestamps. Regenerate
it with `lax lock` when changing requirements or upgrading. By default it is
written next to the requirements file. Use `-r` and `--lockfile` for custom paths.
Local repository paths are relative to the lockfile. Keep the local repository
available, or use `--server` to select a mirror with identical artifacts.

- `lax sync` installs from the lock alone, without querying the current index
  or removing unrelated packages. It checks the pinned dependency graph and
  verifies each archive against the lock. Review lockfile source URLs before use.
- `lax sync --locked` also checks the requested names, constraints and order
  against the adjacent `requirements.yml`. Pass `-r other.yml` to check a
  different file. A mismatch fails before installation.
- `lax install -r requirements.yml --locked` performs the same check. Add
  `role` or `collection` before `install` to check and install just that section.
  Supplying `--lockfile` to an install command also enables locked mode.
- `lax cache warm --lockfile lax.lock` fetches pinned archives without installing.
  Use this on a fresh machine with a committed lock. Local repositories are
  read directly. To transfer an HTTP cache, copy the whole directory selected
  with `--cachedir` and use the same repository URL on the offline machine.

`--offline` disables HTTP fetching for install, lock, sync, cache warm and
repoclosure. A missing or corrupt required file fails the command. Locked
installs need only the lock and archives. Unlocked resolution and repoclosure
also need cached repository metadata. An offline lock without `--prefetch`
only checks that resolution is possible from metadata.

## Manage the HTTP cache

```sh
lax cache info --server https://repo.example.org/ansible
lax cache verify --server https://repo.example.org/ansible
lax cache prune --server https://repo.example.org/ansible
lax cache clean --server https://repo.example.org/ansible
```

These commands work locally on one server's cache. The default cache root
is `~/.ansible/lax_cache`. Online resolution fetches `repometa.json` and
reuses manifests when their hashes match. Rebuild older indexes with
`lax createrepo` to enable manifest hashing. Use `--refresh` to force
downloads during an online operation. It is incompatible with `--offline`.

`verify --server` checks files present against the last cached index.
`verify --lockfile lax.lock` checks that every pinned archive is available
and matches, even without the index. `prune` removes archives absent from
the cached index, including versions an older lock may still need. `clean`
removes cached metadata and archives for the selected URL. Neither cleanup
command changes installed packages. Rewarm and verify before disconnecting.

## Check repository dependencies

```sh
lax repoclosure --server ./repo
lax repoclosure --server ./repo --roles
lax repoclosure --server ./repo --collections
```

The default checks every indexed role and collection release independently,
including older versions. It exits nonzero for broken releases or errors
reading metadata. It does not download or verify artifact archives.

Rebuild older repository indexes with `lax createrepo --dest ./repo` to
include top-level role dependencies from `meta/main.yml` or `meta/main.yaml`.
The indexer also reads legacy dependencies inside `galaxy_info`. Role
archives can have a single enclosing directory or put `meta/` at the root.
Both installers support regular files and directories, without external
`tar` or `cp` executables. Archive links are unsupported.

## Integrity and upgrades

Run `lax createrepo --dest ./repo` on a trusted repository before using
this client with an older index. Publish the updated `repometa.json` with
the matching manifests and archives. The index includes an `artifact_sha256`
map keyed by artifact path. Both roles and collections require a digest.
LAX checks local archives, cached files and fresh downloads. It retries
a corrupt cached artifact from the repository and refuses mismatched bytes.
Galaxy collection sync also checks upstream SHA-256 when provided.

These hashes detect changes relative to the index. Anyone who can replace
both the index and archive can also replace the digest. Use a trusted local
repository or HTTPS server.

LAX stages the whole install under `<dest>/.lax-install` and replaces package
directories by rename. Upgrading removes obsolete files, including local
edits inside the package directory. On commit failure, LAX attempts to
restore earlier packages and metadata in reverse order. Other LAX installs
to that destination are blocked while staging is active.

Individual renames do not give readers a single atomic view of a mixed
upgrade. After an interruption, check that no installer is running before
inspecting the staging directory. If present, `targets.json` maps backup
directories to the original paths. Preserve recovery files until you have
checked the destination and restored any needed backups. A leftover staging
directory blocks the next install.

## Authenticated sync

For `lax crc-sync`, supply the refresh token through `LAX_CRC_TOKEN` from a
secret manager or CI secret. The existing `--token` option takes precedence
but can expose its value in shell history and process listings. Use HTTPS
for the authentication and API endpoints. The refresh request rejects
redirects, and bearer authorization is limited to the configured API origin.
Authenticated API responses bypass the on-disk cache. Rotate tokens that
may have appeared in logs from previous releases.

## Benchmarks

Lax is faster than ansible-galaxy ...

```
# lax collection install --server=https://tannerjc.net/galaxy sivel.acd
real    0m21.897s
user    0m4.660s
sys     0m2.089s


# ansible-galaxy collection install sivel.acd
real    4m35.545s
user    1m12.326s
sys     0m8.316s
```

Why is it faster? It's not because it's written in golang. It's because ansible-galaxy and the galaxy server api have been designed to make a LOT of network requests to find information about collections and to build dependency maps ...

```
$ rm -rf ~/.ansible; ansible-galaxy collection install -vvvv sivel.acd
...
Calling Galaxy at https://galaxy.ansible.com/api/
Found API version 'v3, pulp-v3, v1' with Galaxy server default (https://galaxy.ansible.com/api/)
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/sivel/acd/
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/sivel/acd/versions/?limit=100
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/sivel/acd/versions/6.5.0/
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/awx/awx/
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/awx/awx/versions/?limit=100
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/frr/frr/
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/frr/frr/versions/?limit=100
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/cisco/aci/
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/cisco/aci/versions/?limit=100
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/cisco/asa/
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/cisco/asa/versions/?limit=100
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/cisco/ios/
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/cisco/ios/versions/?limit=100
Calling Galaxy at https://galaxy.ansible.com/api/v3/plugin/ansible/content/published/collections/index/cisco/ios/versions/?limit=100&offset=100
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/cisco/ise/
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/cisco/ise/versions/?limit=100
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/cisco/mso/
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/cisco/mso/versions/?limit=100
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/cisco/nso/
Calling Galaxy at https://galaxy.ansible.com/api/v3/collections/cisco/nso/versions/?limit=100
...
```

ansible-galaxy has to fetch at least 2 api endpoints for every collection it needs to install. To mitigate this requirement, the client tries to cache api data so that subsequent installs aren't so slow. However, the API design still remains a bottleneck.

Lax on the other hand is designed to work more like yum/dnf in that the "server" isn't an API, it is instead just an http based file share. Lax checks for a metadata.json file at the root of the file share and from that definition, fetches a tar.gz of all collection metadata (including dependencies). Using just that metadata, lax compiles a depedency tree and then fetches all the necessary tarballs from the fileshare.

## Installation

See the [User Guide](docs/USERGUIDE.md)

## Usage

See the [User Guide](docs/USERGUIDE.md)

## Contributing

TBD

## License

TBD

## Contact

TBD
