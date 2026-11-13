# MikroTik Cloud Hosted Router (CHR) disk image, x86_64, raw format.
# The image runs unlicensed (free tier, 1 Mbit/s per interface), which is enough for tests.
{
  fetchurl,
  stdenvNoCC,
  unzip,
}:
stdenvNoCC.mkDerivation (finalAttrs: {
  pname = "mikrotik-chr-image";
  version = "7.25";

  src = fetchurl {
    url = "https://download.mikrotik.com/routeros/${finalAttrs.version}/chr-${finalAttrs.version}.img.zip";
    hash = "sha256-a5gSiDUN4qLHoyGL2CCrcCYzuM1s0znyuzTdofGiVQ4=";
  };

  nativeBuildInputs = [unzip];
  sourceRoot = ".";

  installPhase = ''
    install -Dm444 chr-${finalAttrs.version}.img $out/chr.img
  '';

  meta.description = "MikroTik RouterOS ${finalAttrs.version} Cloud Hosted Router raw disk image";
})
