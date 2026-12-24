[![main](https://github.com/cybozu/neco-containers/actions/workflows/main.yaml/badge.svg)](https://github.com/cybozu/neco-containers/actions/workflows/main.yaml)

# Neco Containers

This repository contains Dockerfiles to build OSS products
used in our project, Neco.  They are built from the official
sources, and based on our Ubuntu base image.

See also: [github.com/cybozu/ubuntu-base](https://github.com/cybozu/ubuntu-base).

Built images can be pulled from [ghcr.io/cybozu][ghcr].

## How it works

Subdirectories in this repository have `TAG` and `BRANCH` files
in addition to files to build Docker images.

Each directory that contains a `Dockerfile` must also have a
`build-targets.yaml` alongside it. This file declares the build entries
(image name, scan settings, platforms, etc.) for that Dockerfile, and
its enclosing directory is used as the build context. See the header of
[`generate_matrix`](./generate_matrix) for the full list of fields.

These will be used by GitHub Actions to tag the built images.
GitHub Actions does the following each time commits are pushed to a branch.

1. For each directory containing `TAG` file:
    1. Read `TAG` file and check if the repository at [ghcr.io/cybozu][ghcr] with the same name of the directory.
    2. If the repository contains the same tag in `TAG`, continue to the next directory.
    3. Otherwise, build a Docker image using `Dockerfile` under the directory.
2. If the branch is not `main`, GitHub Actions stops here without pushing.
3. If the branch is `main`, for each directory with a built image:
    1. Tag the built image with tag in `TAG` file.
    2. Push the tagged image to ghcr.io.
    3. If the directory contains `BRANCH` file:
        1. Tag the built image with each tag listed in `BRANCH` file.
            - See [Branch naming](#branch-naming) section for details.
        2. Push the tagged image to ghcr.io.
    4. Sign the pushed image with [cosign](https://github.com/sigstore/cosign) (keyless).
       See [Signatures](#signatures).

## Signatures

Images pushed by the `main` workflow are signed with cosign (keyless) by the identity of the workflow.
The signature records the directory the image was built from as the annotation `dir`.
Every directory shares this identity, so check `dir` to know that the image was built from the expected directory.
Use cosign v3 or later, without logging in; cosign v2 does not find signatures made by cosign v3, which the workflow uses:

```sh
cosign verify ghcr.io/cybozu/<image>:<tag> \
  --certificate-identity https://github.com/cybozu/neco-containers/.github/workflows/main.yaml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  -a dir=<directory>
```

Images pushed before signing was introduced, and those built by other workflows, are not signed.

## Tag naming

Images whose upstream version conform to [Semantic Versioning 2.0.0][semver] should be
tagged like this:

    Upstream version + "." + Container image version

For example, if the upstream version is `X.Y.Z`, the first image for this version will
be tagged as `X.Y.Z.1`.  Likewise, if the upstream version has pre-release part like
`X.Y.Z-beta.3`, the tag will be `X.Y.Z-beta.3.1`.
The container image version will be incremented when some changes are introduced to the image.

If the upstream version has no patch version (`X.Y`), fill the patch version with 0 then
add the container image version _A_ (`X.Y.0.A`).

If the upstream is a Debian package, the format of upstream version is `X.Y.Z-PACKAGE`
where `PACKAGE` is the debian package version.  In this case, use `X.Y.Z.PACKAGE` as
the package version and add the container image version _A_ (`X.Y.Z.PACKAGE.A`).

The container image version _must_ be reset to 1 when the upstream version is changed.

### Example

If the upstream version is "1.2.0-beta.3", the image tag must begin with "1.2.0-beta.3.1".

## Branch naming

If the image is built for an upstream version X.Y.Z, the branch name _should_ be X.Y
for X > 0, or "0" for X == 0.

### BRANCH file format

`BRANCH` file can contain one or more branch names, each separated by a newline.

Example:

```
1.2
latest
```

`latest` is not follow the rules described in [Branch naming](#branch-naming).
In such cases, you can skip the consistency check for specific branches by listing them in a file named `NO_TAG_BRANCH_CONSISTENCY` which exists in the same directory.

Example of `NO_TAG_BRANCH_CONSISTENCY`:

```
latest
```

In this example, the consistency check for branch `1.2` is performed as usual, while the check for `latest` is skipped.

The ability to specify multiple branch names is provided only for limited use cases such as the `latest` tag.
Do not add arbitrary or ad-hoc branch names to the `BRANCH` file.

## Maintenance

The update procedure of each container image is described in `MAINTENANCE.md` in its directory (e.g. [`alertmanager/MAINTENANCE.md`](./alertmanager/MAINTENANCE.md)).
When you add a new container image, add a `MAINTENANCE.md` that describes how to update it.

For components whose Go source code is in neco-containers, all dependent Go modules should be updated if there is no special reason. Kubernetes-related modules such as client-go may be newer than the Kubernetes to be updated. For example, it is acceptable that client-go is v0.30 and Kubernetes is v1.29.

## Takumi Guard

Some Dockerfiles fetch Go modules via Takumi Guard ([setup-takumi-guard-golang](https://github.com/flatt-security/setup-takumi-guard-golang))
by setting `GOPROXY=https://golang.flatt.tech` in their build stage.
The credentials are passed as a BuildKit secret with the ID `netrc`, and mounted only in the `RUN` instructions that need them:

```dockerfile
RUN --mount=type=secret,id=netrc,target=/root/.netrc \
    go mod download
```

In GitHub Actions, the `setup` action writes the credentials to `~/.netrc` and the `build_push` action passes it to the build.
To build such images locally with your Takumi Guard credentials, pass your `~/.netrc` explicitly
(without it, Go modules are fetched from Takumi Guard anonymously):

```sh
docker buildx build --secret id=netrc,src=$HOME/.netrc <dir>
```

Some Dockerfiles fetch npm packages via Takumi Guard.
To build these images locally with your Takumi Guard credentials, add the following to your `~/.npmrc`:

```text
//npm.flatt.tech/:_authToken=<token>
```

Then pass it as a BuildKit secret:

```bash
docker buildx build \
  --secret id=netrc,src=$HOME/.netrc \
  --secret id=npmrc,src=$HOME/.npmrc \
  <dir>
```

Without the npmrc secret, npm registry packages are fetched from Takumi Guard anonymously.

[ghcr]: https://github.com/orgs/cybozu/packages
[semver]: https://semver.org/

## GitHub Actions

### Updating action versions

We use [pinact](https://github.com/suzuki-shunsuke/pinact) to update GitHub Actions versions and pin them to commit hashes.

> [!IMPORTANT]
> When updating, ensure that at least 14 days have passed since the release.
> Specifying `-m 14` (`--min-age 14`) ensures that only actions released 14 or more days ago will be updated.

```sh
PINACT_GITHUB_TOKEN=$(gh auth token) pinact run -m 14 -u
```
