# Release the hub

A release publishes two things of the same version on `ghcr.io`:

- the image `ghcr.io/kubescape/multi-cluster-hub:<version>`;
- the chart `oci://ghcr.io/kubescape/charts/multi-cluster-hub`, version `<version>`.

The chart's `appVersion` is that version too. The released chart names every image by
its digest, never by a tag: the hub, curl for the Jobs, SeaweedFS and Postgres. For
the hub, it is the digest of the release's image. For the others, it is the digest
that the tag in `values.yaml` has at the release, the index of all their platforms.
In git, the digests are empty and the chart runs the images by tag.

A release builds no image. It adds the version as a tag to the image that PROD runs:
the one `deploy/prod/values.yaml` names. The staging workflow built that image, for
`linux/amd64` and `linux/arm64`, attested it, and ran it in staging. The promote pull
request then set it for PROD.

## Cut a release

1. On `main`, set the version as the default `HUB_IMAGE` in
   [deploy/compose/compose.yaml](deploy/compose/compose.yaml) and in the table of
   [deploy/compose/README.md](deploy/compose/README.md). Merge that change.
2. Tag a commit of `main` whose `deploy/prod/values.yaml` names the image to release,
   and push the tag. A tag with a pre-release part, such as `v0.2.0-rc.1`, is
   published too, but Helm installs it only with `--version`.

   ```sh
   git tag -a v0.2.0 -m v0.2.0
   git push origin v0.2.0
   ```

3. The workflow [release](.github/workflows/release.yaml) runs. It:
   1. reads the image of `deploy/prod/values.yaml`, and fails if there is none;
   2. runs the chart's unit tests;
   3. reads the digest of every image, and fails if one is not in its registry;
   4. writes them in `values.yaml`, and the version without the `v` in `Chart.yaml`
      as `version` and `appVersion`;
   5. lints and packages the chart, and fails if it renders an image without a digest;
   6. tags the hub image with the version. The digest stays the same;
   7. attests the provenance of the packaged chart, and pushes it.

   Nothing is pushed before step 6.

`Chart.yaml` in git keeps its version: the tag decides the published one.

## A release and its commit

The image keeps the version it was built with: `sha-<12 hex>`, the first 12 characters
of the commit on `staging`. The hub shows it nowhere; `RELEASE` in the image's
environment holds it. Both tags of the image share one digest. To find the commit of
a release:

```sh
docker buildx imagetools inspect ghcr.io/kubescape/multi-cluster-hub:0.2.0
git show v0.2.0:deploy/prod/values.yaml
```

The first command prints the digest; the image's tag `sha-<12 hex>` has the same one.
The second prints that tag.

## The first release

A push that only creates `staging` from `main` builds nothing: start the staging workflow with `gh workflow run staging.yaml --ref staging`, or from the Actions tab.
The workflows push with the repository's `GITHUB_TOKEN`. A package they create is
private and linked to this repository. After the first release, an owner of the
`kubescape` organization makes the packages `multi-cluster-hub` and
`charts/multi-cluster-hub` public, in each package's settings on GitHub.

## Check a release

```sh
helm show chart oci://ghcr.io/kubescape/charts/multi-cluster-hub --version 0.2.0
helm template hub oci://ghcr.io/kubescape/charts/multi-cluster-hub --version 0.2.0 \
  --set postgres.bundled.enabled=true | grep image:
helm pull oci://ghcr.io/kubescape/charts/multi-cluster-hub --version 0.2.0
gh attestation verify multi-cluster-hub-0.2.0.tgz --repo kubescape/multi-cluster-hub
gh attestation verify oci://ghcr.io/kubescape/multi-cluster-hub:0.2.0 --repo kubescape/multi-cluster-hub
```

Every `image:` line holds `@sha256:`; `helm show values` shows the digests too. The
hub image's attestation comes from the staging workflow, for the same digest.

## When it fails

A failure outside the code, such as the registry, needs only a re-run of the failed
jobs from the Actions tab. For a fix in the code or the PROD values, merge it, then
delete the tag and push it again on the fixed commit. A second push of a version
replaces the image tag and the chart of that version.
