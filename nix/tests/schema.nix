# M1: extract the RouterOS 7.25 schema from a clean CHR over REST.
#
# rosform-schema extract walks the whole command tree with read-only /console/inspect requests. The
# test copies to $out:
#   chr-7.25.txt             the recording
#   routeros-7.25-chr.json   the schema built from it, every menu with source chr
#   diff-home-router.txt         what the schema built from home-router's recordings has and CHR lacks or
#                            has otherwise ("!" missing, "~" missing but merged from home-router)
# It fails when REST stops answering after the syntax requests tikoci/restraml skips, when CHR lacks
# a menu, command or property home-router has that the committed schema does not take from home-router,
# and when the extracted schema differs from the one the committed CHR recording builds to.
{
  pkgs,
  chrImage,
  rosformSchema,
}: let
  testdata = ../../internal/schema/testdata;
  homeRouter = testdata + "/home-router-7.25";
  # The schema home-router's recordings build to, each menu marked with source home-router.
  homeRouterSchema = pkgs.runCommand "routeros-7.25-home-router.json" {} ''
    ${rosformSchema}/bin/rosform-schema build -source home-router -resource ${homeRouter}/system-resource.txt \
      -o $out ${homeRouter}/interface.txt ${homeRouter}/ip.txt ${homeRouter}/other.txt
  '';
  # The schema the committed CHR recording builds to.
  chrSchema = pkgs.runCommand "routeros-7.25-chr.json" {} ''
    ${rosformSchema}/bin/rosform-schema build -source chr -version 7.25 \
      -o $out ${testdata}/chr-7.25/recording.txt
  '';
in
  import ../chr-test.nix {inherit pkgs chrImage;} {
    name = "schema";
    client = {
      environment.systemPackages = [rosformSchema];
      environment.etc."rosform/routeros-7.25-home-router.json".source = homeRouterSchema;
      environment.etc."rosform/routeros-7.25-chr.json".source = chrSchema;
      environment.etc."rosform/routeros-7.25.json".source = ../../schema/routeros-7.25.json;
    };
    testScript = ''
      with subtest("REST answers the syntax of arguments named where, do, else, rule, command, on-error"):
          # tikoci/restraml skips these because asking crashed the REST server. Ask for each and
          # check that REST still answers afterwards.
          for path in ["routing,filter,rule,add,rule", "ip,address,print,where", "do,command",
                       "do,on-error", "if,do", "if,else"]:
              out = client.succeed(shlex.join([
                  "curl", "--silent", "--show-error", "--fail-with-body", "--max-time", "60",
                  "--user", f"{CHR_USER}:{CHR_PASSWORD}",
                  "--header", "Content-Type: application/json",
                  "--data", json.dumps({"request": "syntax", "path": path}),
                  f"{CHR_URL}/console/inspect",
              ]))
              client.log(f"syntax {path}: {out[:200]}")
              client.succeed(
                  f"curl --silent --fail --max-time 60 --user {CHR_USER}:{CHR_PASSWORD} {CHR_URL}/system/resource")

      with subtest("extract the schema over REST"):
          started = time.monotonic()
          # About 18 000 REST requests; under TCG they take about 2.5 minutes.
          client.succeed(
              f"ROSFORM_PASSWORD={CHR_PASSWORD} rosform-schema extract -transport rest"
              f" -url http://{CHR_ADDRESS} -user {CHR_USER} -timeout 5m"
              " -source chr -recording /tmp/chr-7.25.txt -o /tmp/routeros-7.25-chr.json",
              timeout=timedelta(minutes=30),
          )
          client.log(f"extract took {time.monotonic() - started:.0f} s")
          client.copy_from_machine("/tmp/chr-7.25.txt")
          client.copy_from_machine("/tmp/routeros-7.25-chr.json")

      with subtest("CHR has every menu, command and property home-router has"):
          status, out = client.execute(
              "rosform-schema diff -merged /etc/rosform/routeros-7.25.json"
              " /tmp/routeros-7.25-chr.json /etc/rosform/routeros-7.25-home-router.json"
              " > /tmp/diff-home-router.txt 2>&1")
          client.copy_from_machine("/tmp/diff-home-router.txt")
          report = client.succeed("cat /tmp/diff-home-router.txt").splitlines()
          client.log(f"{sum(l.startswith('!') for l in report)} missing, {sum(l.startswith('~') for l in report)}"
                     f" merged from home-router, {sum(l.startswith(' ') for l in report)} other differences")
          t.assertEqual(status, 0, "CHR lacks what home-router has; see diff-home-router.txt")

      with subtest("the extracted schema is the one the committed CHR recording builds to"):
          client.succeed("cmp /tmp/routeros-7.25-chr.json /etc/rosform/routeros-7.25-chr.json")
    '';
  }
