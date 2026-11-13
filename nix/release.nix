# Provider release archives in the layout the OpenTofu and Terraform registries read
# (docs/releasing.org): for each target a zip holding terraform-provider-rosform_v<version>, the
# manifest, and SHA256SUMS over the zips and the manifest. Go cross-compiles every target from
# the host with the provider package's vendored modules, so any system builds all four.
{
  lib,
  stdenv,
  go,
  zip,
  provider,
}: let
  inherit (provider) version;
  name = "terraform-provider-rosform";
  targets = [
    {
      goos = "linux";
      goarch = "amd64";
    }
    {
      goos = "linux";
      goarch = "arm64";
    }
    {
      goos = "darwin";
      goarch = "amd64";
    }
    {
      goos = "darwin";
      goarch = "arm64";
    }
  ];
  # Registry manifest: the provider speaks plugin protocol 6 (terraform-plugin-framework).
  manifest = builtins.toJSON {
    version = 1;
    metadata.protocol_versions = ["6.0"];
  };
  archive = t: "${name}_${version}_${t.goos}_${t.goarch}.zip";
  build = t: ''
    mkdir -p build/${t.goos}_${t.goarch}
    GOOS=${t.goos} GOARCH=${t.goarch} go build -mod=vendor -trimpath -buildvcs=false \
      -ldflags "-s -w -X main.version=${version}" \
      -o build/${t.goos}_${t.goarch}/${name}_v${version} ./cmd/${name}
    touch -t 198001010000 build/${t.goos}_${t.goarch}/${name}_v${version}
    (cd build/${t.goos}_${t.goarch} && zip -X -q $out/${archive t} ${name}_v${version})
  '';
in
  stdenv.mkDerivation {
    pname = "${name}-release";
    inherit version;
    inherit (provider) src;
    nativeBuildInputs = [go zip];
    env = {
      CGO_ENABLED = "0";
      GOFLAGS = "-mod=vendor";
      GOTOOLCHAIN = "local";
    };
    passAsFile = ["manifest"];
    inherit manifest;
    buildPhase = ''
      runHook preBuild
      export GOCACHE=$TMPDIR/go-cache GOPATH=$TMPDIR/go
      cp -r --no-preserve=mode ${provider.goModules} vendor
      mkdir -p $out
      ${lib.concatMapStrings build targets}
      cp $manifestPath $out/${name}_${version}_manifest.json
      (cd $out && sha256sum *.zip ${name}_${version}_manifest.json > ${name}_${version}_SHA256SUMS)
      runHook postBuild
    '';
    dontInstall = true;
    dontFixup = true;
    meta.license = lib.licenses.mpl20;
  }
