---
title: Native payloads
icon: lucide/package-open
summary: Marking a manifest in an image index as a program to run without a container, and what it may contain
---

# Native payloads

A native payload is a program a manager runs as a service of the host, with no
container around it. You publish it in the image index you already publish, as
one more manifest, and mark it so it cannot be taken for a container image.

This page is the contract an index has to meet. A manager running the
[launchd runtime](../reference/manifest.md#launchd) pulls the payload each
service runs and unpacks it, with the rules below
([RFC 0074](https://github.com/morzecrew/morzer/blob/main/.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/design.md)).
A marked manifest changes nothing for anyone pulling the image as a container.

## Why a marker

A platform in an index says what a manifest was built for, not what it is.
`windows/amd64` normally means a Windows container image, and a manager that
took every manifest for its platform as a program would run one. So a manifest
is a payload only when you say so, twice: on the manifest itself, and on its
entry in the index.

```text
index (pinned by digest in the release)
├── linux/amd64     container image
├── linux/arm64     container image
├── unknown/unknown attestation, never chosen
└── darwin/arm64    dev.morzer.payload: native  ← on the entry and on the manifest
```

Docker ignores the annotation, so the container images in the same index pull
as before.

## Mark the manifest when you build it

Set the annotation on the manifest and on its descriptor with buildx, scoped to
the payload's platform:

```sh
docker buildx build \
  --platform linux/amd64,linux/arm64,darwin/arm64 \
  --annotation "manifest[darwin/arm64]:dev.morzer.payload=native" \
  --annotation "manifest-descriptor[darwin/arm64]:dev.morzer.payload=native" \
  --push -t registry.example/demo/agent:1.4.0 .
```

A bake target takes the same two strings in its `annotations` list.

Built alone, the payload's platform comes out as a bare manifest when no
attestation is attached, and buildx silently skips an annotation scoped to a
platform there. Leave the scope off: `manifest:` marks the image manifest with
or without an attestation beside it, and never the attestation.

```sh
docker buildx build --platform darwin/arm64 \
  --annotation "manifest:dev.morzer.payload=native" \
  --push -t registry.example/demo/agent:1.4.0-darwin .
```

## Mark its entry when you assemble the index

If you assemble the index from images built separately, set the entry's
annotation as you assemble it:

```sh
docker buildx imagetools create \
  --annotation "manifest-descriptor[darwin/arm64]:dev.morzer.payload=native" \
  -t registry.example/demo/agent:1.4.0 \
  registry.example/demo/agent:1.4.0-linux \
  registry.example/demo/agent:1.4.0-darwin
```

Then check both marks are there:

```sh
docker buildx imagetools inspect --raw registry.example/demo/agent:1.4.0
```

The darwin entry carries `"dev.morzer.payload": "native"` under
`annotations`, and so does the manifest it points at. The Linux entries carry
neither. [platform-images](https://github.com/morzecrew/platform-images) is
the example to follow: its xray index already carries a darwin/arm64 payload
beside the Linux images, and marking it is
[platform-images#222](https://github.com/morzecrew/platform-images/issues/222).

## What the manager chooses

The release pins the index by digest, as every image is pinned. From it the
manager takes the one manifest whose entry names the host's operating system and
architecture and carries the marker. It refuses the image, naming it and the
platform, when:

- no marked manifest names the platform;
- two do, including two variants of one architecture;
- the entry is marked and the manifest is not, or the other way round;
- the reference pins a single manifest rather than an index.

An image `from: bundle` is read from the bundle's layout instead of the
registry. `release pack` already copies a pinned index whole, the marked
manifest included; see [Bundled images](bundled-images.md).

## What a payload may contain

| Allowed | Refused |
| --- | --- |
| Regular files and directories | Symbolic and hard links, even to a file in the payload |
| Gzip tar layers, in the OCI or Docker media type | zstd, uncompressed and non-distributable layers |
| Layers that add files, sharing directories | A path two layers write as a file, or as a file and a directory |
| | Whiteouts (`.wh.` entries), device nodes, absolute paths and `..` |

Only the executable bit of a file's mode is kept: a file is unpacked as `0755`
or `0644`. The config's entrypoint, user and environment are ignored, since the
service in the release declares those. One budget covers all the layers
together: 20,000 entries, 2 GiB unpacked and 1 GiB in any one file.

Every blob is checked against its digest before a layer is read. The digest
proves the bytes are the ones the release pins; the release's signature is what
says who published them.

The release that pins the index is signed and published as any other; see
[Publishing](publishing.md).
