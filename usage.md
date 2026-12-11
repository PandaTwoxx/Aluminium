# Aluminium Usage Guide

Aluminium is a package, container, and registry system split into two main components:

- `AluminiumCLI/` - A Go/Cobra CLI for installing and uninstalling packages, managing server configuration, administering users and tokens, and launching containers.
- `AluminiumServer/` - A TypeScript/Express API backed by MongoDB. It stores package metadata and prebuilt archives in GridFS.

## Contents

- [Repository index](#repository-index)
- [CLI installation](#cli-installation)
- [Build the CLI from source](#build-the-cli-from-source)
- [CLI configuration](#cli-configuration)
- [Package commands](#package-commands)
- [User and token commands](#user-and-token-commands)
- [Server package management](#server-package-management)
- [Container commands](#container-commands)
- [Container setup documents](#container-setup-documents)
- [Server setup](#server-setup)
- [Server API](#server-api)
- [Development and tests](#development-and-tests)

## Repository index

```text
Aluminium/
├── README.md
├── install.sh                    # Downloads the release binary and configures PATH/alias
├── usage.md                      # This guide
├── AluminiumCLI/
│   ├── aluminium                 # Existing CLI binary
│   ├── build/aluminium           # Existing build output
│   ├── cmd/                      # Cobra commands and CLI entry point
│   ├── internal/
│   │   ├── client/               # HTTP API client and multipart uploads
│   │   ├── config/               # ~/.aluminium/config.json management
│   │   ├── container/            # nerdctl/colima operations and .ac parsing
│   │   ├── graph/                # Package specs, dependency resolution, topological sorting
│   │   ├── install/              # Build/install/uninstall logic and installed state
│   │   └── prompt/               # Interactive terminal prompts
│   └── go.mod
└── AluminiumServer/
    ├── server.ts                 # Express API and MongoDB/GridFS integration
    ├── buildValidation.ts        # Package/build input validation
    ├── docker-compose.yaml       # Local MongoDB + server development stack
    ├── Dockerfile                # Server image build
    ├── k3s-manifests/            # Kubernetes deployment, service, and PVC manifest
    ├── test/validation.test.ts   # Validation test runner
    └── package.json
```

Key local paths:

- `~/.aluminium/config.json` - CLI servers, tokens, search path, and interactive setting
- `~/.aluminium/installed.json` - Installed package name/version/server state
- `~/.aluminium/install/<package>/` - Normal package installation directory
- `~/.aluminium/bin/aluminium` - Installer-managed CLI binary
- `~/.aluminium/env` - Installer-managed `al` alias

## CLI installation

Install or update the CLI on macOS or Linux:

```bash
/bin/bash -c "$(curl -fsSL https://github.com/PandaTwoxx/Aluminium/raw/refs/heads/main/install.sh)"
```

The installer detects macOS/Linux and x86_64/arm64, downloads the matching release binary to `~/.aluminium/bin/aluminium`, and creates an `al` alias in the supported shell configuration file. Reload the shell or add this manually:

```bash
export PATH="$PATH:$HOME/.aluminium/bin"
alias al="aluminium"
```

The CLI self-update command is:

```bash
aluminium update
```

It checks configured search servers and reruns the release installer.

## Build the CLI from source

Prerequisites:

- Go 1.25 or later

```bash
cd AluminiumCLI
go mod download
go build -o aluminium ./cmd/aluminium
```

Run tests:

```bash
cd AluminiumCLI
go test ./...
```

Run the source build directly:

```bash
cd AluminiumCLI
go run ./cmd/aluminium --help
```

The root binary supports:

```bash
aluminium --version
aluminium -v
aluminium --interactive
aluminium --no-interactive
aluminium --help
```

## CLI configuration

The default server is `https://aluminium-server.warmraisin.com`.

```bash
aluminium config show
aluminium config set-default-server https://server.example.com
aluminium config add-server https://mirror.example.com
aluminium config remove-server https://mirror.example.com
aluminium config set-token https://server.example.com ALUM+...
aluminium config set-interactive true
aluminium config set-interactive false
```

Example `~/.aluminium/config.json`:

```json
{
  "default_server": "https://aluminium-server.warmraisin.com",
  "search_servers": [
    "https://aluminium-server.warmraisin.com"
  ],
  "servers": {
    "https://aluminium-server.warmraisin.com": {
      "token": "ALUM+..."
    }
  },
  "interactive": true
}
```

Server and token command flags override this file:

```bash
--server https://server.example.com
--auth-token ALUM+...
```

## Package commands

Install, upgrade, and uninstall:

```bash
aluminium install curl
aluminium install curl@8.0.0 openssl@3.0.0
aluminium install curl --force
aluminium install curl --output /custom/prefix
aluminium install curl --verbose

aluminium upgrade
aluminium upgrade curl openssl
aluminium upgrade --all --verbose

aluminium uninstall curl
aluminium uninstall curl@8.0.0
aluminium uninstall curl --force
```

Package specs use `name@version`, as in `curl@8.0.0`. Version-less specs request the latest suitable package. Installation resolves dependencies across `config.search_servers`, performs a topological sort, and skips an already installed matching version unless `--force` is used.

### Package build systems

The server supports these build system values:

- `none`
- `cmake`
- `make`
- `meson`
- `custom`

Package metadata can include:

- `dependencies`
- `forge`
- `buildFlags`
- `sourceDir`
- custom build, install, and uninstall scripts

Forge packages may prompt for an output directory and install to the directory supplied by `--output`. Custom build systems and forge registration require appropriate server scopes.

## User and token commands

Create a user:

```bash
aluminium user create \
  --username developer \
  --password 'secret' \
  --email developer@example.com
```

Create a user and token:

```bash
aluminium user create \
  --username developer \
  --password 'secret' \
  --email developer@example.com \
  --create-token \
  --scopes read \
  --save-config
```

Log in and create a token:

```bash
aluminium login --username developer --password 'secret' --scopes read --save-config
```

Token commands:

```bash
aluminium token create --username developer --password 'secret' --scopes read --save-config
aluminium token list
aluminium token validate --token ALUM+...
aluminium token revoke --token ALUM+... --password 'secret'
```

Scope commands:

```bash
aluminium scope get-user
aluminium scope get-token
aluminium scope grant --username developer --scope write
```

Supported scopes are `read`, `write`, `dev`, and `admin`. New users begin with `read`. A user cannot grant elevated scopes to themselves by creating a user or token. Only an authenticated administrator can grant `write`, `dev`, or `admin` using `scope grant`.

For example, an administrator can give a user package-management permission:

```bash
aluminium scope grant --username developer --scope write
aluminium scope grant --username developer --scope dev
aluminium scope grant --username developer --scope admin
```

After the administrator grants a scope, the user must create a new token that includes that scope. A token can only request scopes owned by the user unless the user has `admin`. The `admin` scope is hierarchical for permission checks.

## Server package management

Register a package:

```bash
aluminium package register \
  --name example \
  --version 1.0.0 \
  --build-system cmake \
  --dependencies zlib@1.3.0 \
  --source-dir https://github.com/example/example.git \
  --build-flags '-DBUILD_TESTING=OFF'
```

Custom package example:

```bash
aluminium package register \
  --name example \
  --version 1.0.0 \
  --build-system custom \
  --source-dir https://github.com/example/example.git \
  --custom-build 'make -j2' \
  --custom-install 'make install' \
  --custom-uninstall 'make uninstall'
```

Other package operations:

```bash
aluminium package list
aluminium package get --name example --version 1.0.0
aluminium package edit --name example --version 1.0.0
aluminium package upload-binary --name example --version 1.0.0 --file ./example.tar.gz
aluminium package download-binary --name example --version 1.0.0 --output ./example.tar.gz
aluminium package delete-binary --name example --version 1.0.0
aluminium package delete --name example --version 1.0.0
```

Package operations require an authenticated token. Registration and updates require `write`; listing and downloading package details require `read`.

Only an administrator can add `write`, `dev`, or `admin` to a user. After an administrator grants the required scope, that user can create a token containing it and use it for package operations.

Prebuilt uploads use multipart field `package`. The maximum upload size is 50 MB for normal users and 2 GB for users or tokens with `dev` or `admin`.

## Container commands

The container subsystem uses `nerdctl` and Colima. It checks that these tools are available before launching containers.

```bash
aluminium container launch ubuntu
aluminium container launch ubuntu --name dev --replicas 2 --interactive
aluminium container launch setup.ac --name demo --replicas 1
aluminium container launch ubuntu --source aluminium

aluminium container ps
aluminium container ps --all
aluminium container start dev
aluminium container stop dev
aluminium container restart dev
aluminium container delete dev
aluminium container delete dev --force
aluminium container exec dev bash
aluminium container exec dev
aluminium container publish setup.ac --source aluminium
aluminium container publish my-image --source dockerhub
aluminium container pull ubuntu --source dockerhub
aluminium container pull example-image --source aluminium
```

Launch flags:

- `--name`
- `--replicas`
- `--source dockerhub|aluminium`
- `--interactive` / `--tty`
- `--restart no|always|unless-stopped|on-failure`
- `--shell-path`
- `--packages`

Container operations can inherit `--server` and `--auth-token` from the container parent command.

## Container setup documents

Setup files use the `.ac` format:

```text
# Example setup.ac
use source dockerhub
use image ubuntu:24.04
use aluminium-packages: curl openssl
set name dev
set replicas 2
set interactive-shell true
set interactive-shell-path /bin/bash
set restart-policy always
copy ./config.txt /tmp/config.txt
run apt-get update
run apt-get install -y build-essential
wait package-installed curl
wait all-packages-installed
finalize
```

Supported directives:

- `use source <dockerhub|aluminium>`
- `use image <image>`
- `use aluminium-packages: <packages...>` or `use aluminium-packages <packages...>`
- `copy <source> <destination>`
- `run <command>`
- `wait package-installed <package>`
- `wait all-packages-installed`
- `set interactive-shell <true|false>`
- `set interactive-shell-path <path>`
- `set restart-policy <policy>`
- `set name <name>`
- `set replicas <number>`
- `finalize`

Launch a setup document with:

```bash
aluminium container launch setup.ac
```

## Server setup

### Docker Compose

From the repository root:

```bash
docker compose --project-directory . -f AluminiumServer/docker-compose.yaml up --build -d
docker compose --project-directory . -f AluminiumServer/docker-compose.yaml logs -f app
docker compose --project-directory . -f AluminiumServer/docker-compose.yaml down
```

The Compose stack provides:

- MongoDB 8.2 on `27017`
- Aluminium server on `http://localhost:3000`
- A named `mongodb_data` volume for `/data/db`
- `MONGO_URI=mongodb://mongodb-local:27017/aluminium_packages`

MongoDB is initialized with database `aluminium_packages`, but the server defaults its database name to `aluminium` unless `DB_NAME` is set. Set `DB_NAME=aluminium_packages` in the Compose environment if package and user collections must live in that database explicitly.

### Build and run locally

Prerequisites:

- Node.js
- MongoDB

```bash
cd AluminiumServer
npm ci
npx tsc
MONGO_URI=mongodb://localhost:27017 \
DB_NAME=aluminium \
PORT=3000 \
node dist/server.js
```

Environment variables:

- `PORT` - HTTP listen port; default `3000`
- `MONGO_URI` - MongoDB connection string; default `mongodb://localhost:27017`
- `DB_NAME` - MongoDB database name; default `aluminium`

Validation tests:

```bash
cd AluminiumServer
npm test
```

The Docker image uses `node:26-alpine`, runs `npx tsc`, and starts `dist/server.js`.

### Kubernetes/K3s

The manifest [AluminiumServer/k3s-manifests/aluminium-stack.yaml](AluminiumServer/k3s-manifests/aluminium-stack.yaml) creates:

- A 40 Gi MongoDB `PersistentVolumeClaim`
- MongoDB deployment and `ClusterIP` service
- Aluminium server deployment and `ClusterIP` service
- MongoDB environment database `aluminium_packages`
- Server `MONGO_URI=mongodb://mongodb-local:27017/aluminium_packages`

Deploy:

```bash
kubectl apply -f AluminiumServer/k3s-manifests/aluminium-stack.yaml
kubectl get pods
kubectl get svc
```

The manifest references a pinned server image by commit in `ghcr.io/pandatwoxx/aluminium/aluminium-server`.

## Server API

All authenticated endpoints use:

```text
Authorization: Bearer ALUM+...
Content-Type: application/json
```

| Method | Endpoint | Purpose | Scope |
|---|---|---|---|
| `GET` | `/` | Development status and first ten GridFS files | None |
| `POST` | `/api/createUser` | Create a user | None |
| `POST` | `/api/deleteUser` | Delete a user with username/password | None |
| `POST` | `/api/generateToken` | Generate a token | Credential check |
| `GET` | `/api/listTokens` | List active tokens | Valid token |
| `POST` | `/api/revokeToken` | Revoke a token with password | Credential check |
| `POST` | `/api/validateToken` | Validate a token | None |
| `POST` | `/api/grantScope` | Grant a scope to a user | `admin` |
| `GET` | `/api/getUserScopes` | Return the current user's scopes | Valid token |
| `GET` | `/api/getTokenScopes` | Return the current token's scopes | Valid token |
| `POST` | `/api/registerPackage` | Register package metadata | `write` |
| `POST` | `/api/updatePackage` | Edit package metadata | `write` |
| `GET` | `/api/listPackages` | List package metadata | `read` |
| `GET` | `/api/getPackage` | Get package metadata from JSON body | `read` |
| `POST` | `/api/uploadPrebuilt` | Upload a prebuilt archive as multipart field `package` | `write` |
| `POST` | `/api/downloadPrebuilt` | Download a prebuilt archive | `read` |
| `POST` | `/api/deletePrebuilt` | Delete a prebuilt archive | Package owner/admin |
| `POST` | `/api/deletePackage` | Delete package metadata | Package owner/admin |

Example requests:

```bash
curl -X POST http://localhost:3000/api/createUser \
  -H 'Content-Type: application/json' \
  -d '{"username":"developer","password":"secret","email":"developer@example.com"}'

curl -X POST http://localhost:3000/api/generateToken \
  -H 'Content-Type: application/json' \
  -d '{"username":"developer","password":"secret","scopes":["read"]}'

curl http://localhost:3000/api/listPackages \
  -H 'Authorization: Bearer ALUM+...'

curl -X POST http://localhost:3000/api/getPackage \
  -H 'Authorization: Bearer ALUM+...' \
  -H 'Content-Type: application/json' \
  -d '{"name":"example","version":"1.0.0"}'

curl -X POST http://localhost:3000/api/uploadPrebuilt \
  -H 'Authorization: Bearer ALUM+...' \
  -F 'name=example' \
  -F 'version=1.0.0' \
  -F 'packageName=example' \
  -F 'package=@./example.tar.gz'
```

Package names allow letters, digits, `.`, `_`, and `-` (up to 100 characters). Package versions allow letters, digits, `.`, `_`, `+`, and `-` (up to 100 characters).

## Development and tests

Go CLI tests:

```bash
cd AluminiumCLI
go test ./...
```

Server validation tests:

```bash
cd AluminiumServer
npm test
```

Server TypeScript build:

```bash
cd AluminiumServer
npm ci
npx tsc
```
