# Compliance frameworks and the regolibrary catalogue

The hub scores the configuration scans of its clusters against compliance frameworks.
They come from two places:

- **The regolibrary catalogue**: the compliance frameworks of a
  [regolibrary](https://github.com/kubescape/regolibrary) release, such as NSA, MITRE and
  the CIS benchmarks, and the name and severity of every control. They cannot change.
- **Custom frameworks**: lists of controls made on the **Frameworks** page or with
  `POST /api/v1/frameworks`. A custom framework hides one of the catalogue of the same name.

## Where the catalogue comes from

The hub image holds the catalogue of the latest release at its build: the bundled one.
At start, each hub process also loads the latest release from GitHub, where the Kubescape
CLI downloads it, and stores it in the hub's database. Every hub process scores with the
stored catalogue, and follows within seconds when another process stores a new one.

The **Reload catalogue** button on the Frameworks page loads the release again, for every
hub process. So does the API, which can also name a release:

```sh
curl -s -X POST -H "Authorization: Bearer $TOKEN" $HUB/api/v1/controls/reload | jq
curl -s -X POST -H "Authorization: Bearer $TOKEN" -d '{"version": "v2.0.39"}' \
  $HUB/api/v1/controls/reload | jq
```

A release named this way stays until the next reload or the next start of a hub process,
which loads the configured URL again. Custom frameworks stay across a reload; their
unknown controls follow the new catalogue.

## Which catalogue is in use

The Frameworks page shows it above the list. `GET /api/v1/controls` answers it in
`catalogue`: its version, `bundled` or the URL it came from, and when it was loaded.
In `/metrics`, `kubescape_hub_regolibrary_catalogue_info` says the same.

The version is the numbered release, such as `regolibrary/v2.0.39`. GitHub's latest
release is the rolling tag `v2`; the hub finds the numbered tag on the same commit in the
repository's git refs, and loads that release's files. When it cannot, it loads the files
of `v2` and names the catalogue `regolibrary/v2`. A mirror's catalogue is named by the
directory of its files, or `unknown`.

## Configure it

| Chart value | Config file | Default | Meaning |
|---|---|---|---|
| `config.catalogue.load` | `catalogue.load` | `true` | Load catalogues at start and on a reload |
| `config.catalogue.url` | `catalogue.url` | latest release on GitHub | Where the release's files are |

- **Air-gapped hub**: `load: false`. The hub makes no outbound call and scores with the
  bundled catalogue. The Frameworks page has no reload button then.
- **Pin a release**: set the URL of its files, such as
  `https://github.com/kubescape/regolibrary/releases/download/v2.0.39`.
- **Mirror**: serve the files `frameworks`, `controls` and, if you have it,
  `checksums.txt` of a release under one URL, and set that URL.

A catalogue loaded from a URL in the config is used even when the bundled one is newer.
With the default URL, a bundled catalogue of a newer numbered release wins over a stored
one of an older numbered release, for example after an image upgrade.

## When something fails

- **A load at start fails**: the hub starts anyway, with the stored catalogue, or the
  bundled one when none is stored.
- **A reload fails**: the catalogue in use stays. The API answers `502` with the reason,
  and the Frameworks page shows it.
- **The stored catalogue does not parse**: the hub uses the bundled one, and logs why.
- **Two reloads at once**, from two hub processes: one of them ends up stored, and every
  process scores with that one.

When a release publishes `checksums.txt`, the hub checks the SHA-256 of the files it
loads against it, and refuses files that do not match. It does not check the signature
of `checksums.txt`; it relies on HTTPS for that.
