"""Tests of scripts/upgrade-data: the support dates and the EKS add-on versions
the upgrade check embeds.

Run: python3 -m unittest discover -s scripts -p 'test_upgrade_data.py'
"""
from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "upgrade-data"

LABELS = {
    "kubernetes": {"eoas": "Active Support", "eol": "Maintenance Support", "eoes": None},
    "amazon-eks": {"eoas": None, "eol": "End of Support", "eoes": "Extended Support"},
    "google-kubernetes-engine": {"eoas": "Active Support", "eol": "Standard Support", "eoes": "Extended Support"},
    "azure-kubernetes-service": {"eoas": None, "eol": "Support", "eoes": "LTS Support"},
}


def product(name: str, releases: list[dict], labels: dict | None = None) -> dict:
    return {"result": {"name": name, "labels": labels or LABELS[name], "releases": releases}}


def release(minor: str, **dates: str | None) -> dict:
    entry = {"name": minor, "releaseDate": dates.pop("released", "2026-01-01")}
    entry.update({f"{key}From": value for key, value in dates.items()})
    return entry


class UpgradeDataTest(unittest.TestCase):
    def run_script(self, products: dict[str, dict]) -> tuple[subprocess.CompletedProcess, dict | None]:
        with tempfile.TemporaryDirectory() as tmp:
            src = Path(tmp) / "src"
            src.mkdir()
            for name, body in products.items():
                (src / f"{name}.json").write_text(json.dumps(body), encoding="utf-8")
            out = Path(tmp) / "support.json"
            proc = subprocess.run(
                [sys.executable, str(SCRIPT), "generate", "--from-dir", str(src), "--out", str(out), "--date", "2026-12-13"],
                capture_output=True, text=True, check=False)
            data = json.loads(out.read_text(encoding="utf-8")) if out.exists() else None
            return proc, data

    def all_products(self, **overrides: dict) -> dict[str, dict]:
        products = {
            "kubernetes": product("kubernetes", [
                release("1.36", eoas="2027-04-28", eol="2027-06-28"),
                release("1.37", eoas="2027-08-28", eol="2027-10-28"),
                release("1.19", eoas="2021-09-28", eol="2021-10-28"),
            ]),
            "amazon-eks": product("amazon-eks", [release("1.37", eol="2027-12-01", eoes="2028-12-01")]),
            "google-kubernetes-engine": product("google-kubernetes-engine", [release("1.37", eoas="2027-10-31", eol="2027-12-22")]),
            "azure-kubernetes-service": product("azure-kubernetes-service", [release("1.37", eol="2027-10-31", eoes=None)]),
        }
        products.update(overrides)
        return products

    def test_writes_phases_in_order_newest_first(self):
        proc, data = self.run_script(self.all_products())
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(data["date"], "2026-12-13")
        k8s = data["products"]["kubernetes"]
        self.assertEqual(k8s["phases"], ["Active support", "Maintenance support"])
        self.assertEqual([r["minor"] for r in k8s["releases"]], ["1.37", "1.36"], "1.19 is dropped, order is newest first")
        self.assertEqual(k8s["releases"][0]["ends"], ["2027-08-28", "2027-10-28"])
        eks = data["products"]["amazon-eks"]
        self.assertEqual(eks["phases"], ["Standard support", "Extended support"])
        self.assertEqual(eks["releases"][0]["ends"], ["2027-12-01", "2028-12-01"])
        self.assertEqual(data["products"]["azure-kubernetes-service"]["releases"][0]["ends"], ["2027-10-31", None])

    def test_changed_label_stops_the_run(self):
        labels = dict(LABELS["amazon-eks"], eoes="Something Else")
        proc, data = self.run_script(self.all_products(**{
            "amazon-eks": product("amazon-eks", [release("1.37", eol="2027-12-01", eoes="2028-12-01")], labels),
        }))
        self.assertEqual(proc.returncode, 1)
        self.assertIn("label of eoes", proc.stderr)
        self.assertIsNone(data, "nothing is written on a failed run")

    def test_bad_date_and_bad_name_stop_the_run(self):
        for bad in (release("1.37", eol="soon", eoes=None), {"name": "2.0", "releaseDate": "2026-01-01"}):
            proc, _ = self.run_script(self.all_products(**{
                "azure-kubernetes-service": product("azure-kubernetes-service", [bad]),
            }))
            self.assertEqual(proc.returncode, 1, bad)

    def test_product_without_releases_stops_the_run(self):
        proc, _ = self.run_script(self.all_products(**{"google-kubernetes-engine": product("google-kubernetes-engine", [])}))
        self.assertEqual(proc.returncode, 1)
        self.assertIn("no releases", proc.stderr)


ADDONS = (
    "vpc-cni", "coredns", "kube-proxy", "aws-ebs-csi-driver", "aws-efs-csi-driver",
    "snapshot-controller", "aws-guardduty-agent", "aws-mountpoint-s3-csi-driver",
    "eks-node-monitoring-agent", "metrics-server",
)


def addon_version(version: str, *minors: str, default: tuple[str, ...] = ()) -> dict:
    return {"addonVersion": version, "compatibilities": [
        {"clusterVersion": minor, "platformVersions": ["*"], "defaultVersion": minor in default} for minor in minors]}


def answer(**overrides: list[dict]) -> dict:
    """A describe-addon-versions answer with every known add-on, plus one the
    check does not know."""
    addons = {name: [addon_version("v1.0.0-eksbuild.1", "1.36", "1.37", default=("1.36", "1.37"))] for name in ADDONS}
    addons.update(overrides)
    entries = [{"addonName": name, "addonVersions": versions} for name, versions in addons.items()]
    entries.append({"addonName": "some-partner-addon", "addonVersions": [addon_version("1.0.0", "1.37")]})
    return {"addons": entries}


class AddonsDataTest(unittest.TestCase):
    def run_script(self, raw: dict) -> tuple[subprocess.CompletedProcess, dict | None]:
        with tempfile.TemporaryDirectory() as tmp:
            src = Path(tmp) / "answer.json"
            src.write_text(json.dumps(raw), encoding="utf-8")
            out = Path(tmp) / "eks-addons.json"
            proc = subprocess.run(
                [sys.executable, str(SCRIPT), "addons", "--from", str(src), "--out", str(out), "--date", "2026-12-14"],
                capture_output=True, text=True, check=False)
            data = json.loads(out.read_text(encoding="utf-8")) if out.exists() else None
            return proc, data

    def test_keeps_known_addons_versions_newest_first_and_defaults(self):
        proc, data = self.run_script(answer(coredns=[
            addon_version("v1.13.2-eksbuild.9", "1.35", "1.36"),
            addon_version("v1.14.7-eksbuild.44", "1.36", "1.37", default=("1.37",)),
            addon_version("v1.14.7-eksbuild.42", "1.35", "1.36", "1.37", default=("1.35", "1.36")),
            addon_version("v1.8.7-eksbuild.1", "1.19", "1.21"),
        ]))
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(data["date"], "2026-12-14")
        self.assertEqual(sorted(data["addons"]), sorted(ADDONS), "the partner add-on is dropped")
        coredns = data["addons"]["coredns"]
        self.assertEqual([v["version"] for v in coredns["versions"]],
                         ["v1.14.7-eksbuild.44", "v1.14.7-eksbuild.42", "v1.13.2-eksbuild.9", "v1.8.7-eksbuild.1"],
                         "newest first: x.y.z, then the eksbuild number")
        self.assertEqual(coredns["versions"][3]["minors"], ["1.21"], "minors before 1.20 are dropped")
        self.assertEqual(coredns["defaults"], {"1.35": "v1.14.7-eksbuild.42", "1.36": "v1.14.7-eksbuild.42", "1.37": "v1.14.7-eksbuild.44"})

    def test_missing_addon_stops_the_run(self):
        raw = answer()
        raw["addons"] = [a for a in raw["addons"] if a["addonName"] != "kube-proxy"]
        proc, data = self.run_script(raw)
        self.assertEqual(proc.returncode, 1)
        self.assertIn("not in the answer: kube-proxy", proc.stderr)
        self.assertIsNone(data, "nothing is written on a failed run")

    def test_saved_answer_needs_its_date(self):
        with tempfile.TemporaryDirectory() as tmp:
            src = Path(tmp) / "answer.json"
            src.write_text(json.dumps(answer()), encoding="utf-8")
            out = Path(tmp) / "eks-addons.json"
            proc = subprocess.run([sys.executable, str(SCRIPT), "addons", "--from", str(src), "--out", str(out)],
                                  capture_output=True, text=True, check=False)
            self.assertEqual(proc.returncode, 2)
            self.assertIn("--from needs --date", proc.stderr)
            self.assertFalse(out.exists())

    def test_bad_version_minor_or_two_defaults_stop_the_run(self):
        for versions in (
            [addon_version("latest", "1.37")],
            [addon_version("v1.0.0", "2.0")],
            [addon_version("v1.0.0", "1.37", default=("1.37",)), addon_version("v1.0.1", "1.37", default=("1.37",))],
        ):
            proc, _ = self.run_script(answer(coredns=versions))
            self.assertEqual(proc.returncode, 1, versions)


if __name__ == "__main__":
    unittest.main()
