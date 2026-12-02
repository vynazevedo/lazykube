import contextlib
import io
import os
from pathlib import Path
import re
import runpy
import unittest
from unittest.mock import patch
import urllib.error


SCRIPT = Path(__file__).with_name("check-release.py")
WORKFLOWS = Path(__file__).resolve().parent.parent / ".github" / "workflows"
RELEASE_TOOLS = (
    "actions/setup-go",
    "anchore/sbom-action/download-syft",
    "sigstore/cosign-installer",
    "goreleaser/goreleaser-action",
)


def steps(path, job):
    text = (WORKFLOWS / path).read_text()
    body = re.search(rf"^  {re.escape(job)}:\n((?:    .*\n|\n)+)", text, re.M).group(1)
    out = {}
    for step in re.split(r"^      - ", body, flags=re.M)[1:]:
        used = re.match(r"uses: ([^@\s]+)@([0-9a-f]{40})\n", step)
        if used and used.group(1) in RELEASE_TOOLS:
            inputs = dict(re.findall(r"^          ([a-z-]+): (\S.*)$", step, re.M))
            inputs.pop("args", None)
            out[used.group(1)] = (used.group(2), inputs)
    return out


class RehearsalTest(unittest.TestCase):
    def test_rehearsal_installs_what_the_release_uses(self):
        release, rehearsal = steps("release.yml", "release"), steps("ci.yaml", "release-rehearsal")
        self.assertEqual(sorted(release), sorted(RELEASE_TOOLS))
        self.assertEqual(release, rehearsal)

    def test_rehearsal_cannot_sign_or_publish(self):
        text = (WORKFLOWS / "ci.yaml").read_text()
        body = re.search(r"^  release-rehearsal:\n((?:    .*\n|\n)+)", text, re.M).group(1)
        for forbidden in ("secrets.", "id-token", "permissions:", "sign-blob --yes", "gh release", "GITHUB_TOKEN"):
            self.assertNotIn(forbidden, body)
        self.assertIn("args: release --snapshot --clean", body)
        self.assertRegex(text, r"(?m)^permissions:\n  contents: read$")
        self.assertIn("release-rehearsal]", text)

    def test_signing_matches_the_documented_verification(self):
        release = (WORKFLOWS / "release.yml").read_text()
        readme = (WORKFLOWS.parent.parent / "README.md").read_text()
        self.assertIn("cosign sign-blob --yes --bundle dist/checksums.txt.sigstore.json dist/checksums.txt", release)
        self.assertIn("--bundle checksums.txt.sigstore.json", readme)
        self.assertIn("workflows/release.yml@refs/tags/$VERSION", readme)
        version = re.search(r"cosign-release: (v[0-9.]+)", release).group(1)
        self.assertIn(f"Cosign {version.lstrip('v')}", readme)


class ReleaseGuardTest(unittest.TestCase):
    def execute(self, status=200, body=b'{"draft": true}', failure=None):
        response = io.BytesIO(body)
        response.status = status
        env = {
            "RELEASE_TAG": "v1.0.0/test",
            "GITHUB_REPOSITORY": "owner/repo",
            "GITHUB_API_URL": "https://api.github.com",
            "GH_TOKEN": "fixture",
        }
        with patch.dict(os.environ, env, clear=True), patch(
            "urllib.request.urlopen", return_value=response, side_effect=failure
        ) as opened, contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            try:
                runpy.run_path(str(SCRIPT), run_name="__main__")
            except SystemExit as error:
                return error.code
            self.assertTrue(opened.call_args.args[0].full_url.endswith("v1.0.0%2Ftest"))
            return 0

    def test_draft_allowed(self):
        self.assertEqual(self.execute(), 0)

    def test_missing_allowed(self):
        error = urllib.error.HTTPError("fixture", 404, "missing", {}, None)
        self.assertEqual(self.execute(failure=error), 0)

    def test_public_or_invalid_refused(self):
        for body in (b'{"draft": false}', b'{}', b'null', b'[]', b'{"draft": "true"}', b'broken'):
            with self.subTest(body=body):
                self.assertEqual(self.execute(body=body), 1)

    def test_api_failures_refused(self):
        for code in (401, 403, 429, 500, 502):
            with self.subTest(code=code):
                error = urllib.error.HTTPError("fixture", code, "failure", {}, None)
                self.assertEqual(self.execute(failure=error), 1)
        self.assertEqual(self.execute(failure=urllib.error.URLError("offline")), 1)
        self.assertEqual(self.execute(failure=TimeoutError("timeout")), 1)
        self.assertEqual(self.execute(status=202), 1)


if __name__ == "__main__":
    unittest.main()
