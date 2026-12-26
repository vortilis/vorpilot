"""Tests of scripts/price-data: the prices of cloud nodes the app embeds, from
small copies of the tables it reads.

Run: python3 -m unittest discover -s scripts -p 'test_price_data.py'
"""
from __future__ import annotations

import gzip
import json
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "price-data"

AWS_REGIONS = ("us-east-1", "eu-west-1", "eu-central-1", "ap-south-1")


def opencost(cloud: str, region: str, name: str, spot: bool = False, product: str | None = None, **prices: float) -> dict:
    units = {"node": "hr", "cpu": "vCPU-hr", "ram": "GiB-hr", "gpu": "GPU-hr"}
    row = {
        "properties": {"provider": cloud, "region": region, "instanceType": name, "provisioning": "spot" if spot else "on-demand"},
        "prices": {resource: {"unit": units[resource], "price": price} for resource, price in prices.items()},
    }
    if product:
        row["properties"]["labels"] = {"nvidia.com/gpu.product": product}
    return row


def google(prices: dict[str, dict[str, tuple[float, float | None]]]) -> str:
    """Cyclenerd's pricing.yml: {type: {region: (hour, hour_spot)}}."""
    lines = ["---", "about:", "  generated: Thu Dec 17 10:37:03 2026", "compute:", "  instance:"]
    for name, regions in prices.items():
        lines += [f"    {name}:", "      cost:"]
        for region, (hour, spot) in regions.items():
            lines += [f"        {region}:", f"          hour: {hour}"]
            if spot is not None:
                lines.append(f"          hour_spot: {spot}")
            lines.append(f"          month: {hour * 730}")
        lines.append("      cpu: 8")
    lines += ["  license:", "    windows:", "      cost:", "        us-central1:", "          hour: 9.9"]
    return "\n".join(lines) + "\n"


class PriceDataTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.src, self.out = Path(self.tmp.name) / "src", Path(self.tmp.name) / "out"
        self.src.mkdir()
        # n2: a vCPU at 0.03, a GiB at 0.004.
        self.google = {
            "n2-standard-8": {"us-central1": (0.368, 0.1), "europe-west6": (0.368, None)},
            "n2-highmem-8": {"us-central1": (0.496, 0.14), "europe-west6": (0.496, None)},
            "custom-1-7680-ext": {"us-central1": (0.07, 0.02)},
        }
        self.rows = [opencost("AWS", region, "m5.large", node=0.1) for region in AWS_REGIONS]
        self.rows += [
            opencost("AWS", "us-east-1", "m5.large", spot=True, node=0.04),
            opencost("Azure", "westeurope", "Standard_D4s_v5 ", node=0.23000000417232513),
            opencost("Azure", "westeurope", "Dasv5_Type1", node=8),
            opencost("Azure", "Global", "Standard_B1s", node=0),
            opencost("Azure", "westeurope", "Standard_Free", node=0),
            opencost("GCP", "us-central1", "n2-standard", cpu=0.03, ram=0.004),
            opencost("Azure", "westeurope", "Standard_D4s_v5", spot=True, node=0.04),
        ]
        self.rows += [opencost("GCP", "us-central1", "n2-standard", product=f"Tesla-{model}", cpu=0.03, ram=0.004, gpu=0.35)
                      for model in ("P4", "P100", "V100", "T4")]
        self.aws_check = {"m5.large": 0.1}
        self.azure_check = {"Standard_D4s_v5": 0.23}

    def run_script(self) -> subprocess.CompletedProcess:
        (self.src / "opencost.jsonl").write_text("".join(json.dumps(row) + "\n" for row in self.rows), encoding="utf-8")
        (self.src / "cyclenerd.yml").write_text(google(self.google), encoding="utf-8")
        aws = "\n".join(f'\t\t"{name}": {price:.6f},' for name, price in self.aws_check.items())
        (self.src / "karpenter-aws.go").write_text('\t"us-east-1": {\n' + aws + "\n\t},\n", encoding="utf-8")
        azure = "\n".join(f'\t\t"{name}":    {price:.6f},' for name, price in self.azure_check.items())
        (self.src / "karpenter-azure.go").write_text(
            '\tinitialOnDemandPrices["westeurope"] = map[string]float64{\n' + azure + "\n\t}\n", encoding="utf-8")
        origin = {"commit": "abc", "date": "2026-10-06"}
        (self.src / "origins.json").write_text(json.dumps({
            "opencost.jsonl": origin, "cyclenerd.yml": {"commit": "def", "date": "2026-12-17"},
            "karpenter-aws.go": origin, "karpenter-azure.go": origin,
        }), encoding="utf-8")
        return subprocess.run([sys.executable, str(SCRIPT), "--from-dir", str(self.src), "--out", str(self.out)],
                              capture_output=True, text=True, check=False)

    def written(self, cloud: str, region: str) -> dict[str, tuple[str, str]]:
        text = gzip.decompress((self.out / cloud / f"{region}.csv.gz").read_bytes()).decode("utf-8")
        return {name: (on_demand, spot) for name, on_demand, spot in (line.split(",") for line in text.splitlines())}

    def assert_stops(self, *said: str):
        proc = self.run_script()
        self.assertEqual(proc.returncode, 1, proc.stdout)
        for text in said:
            self.assertIn(text, proc.stderr)
        self.assertFalse(self.out.exists(), "nothing is written on a failed run")

    def test_writes_every_region(self):
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(self.written("aws", "us-east-1"), {"m5.large": ("0.1", "0.04")})
        self.assertEqual(self.written("aws", "eu-west-1"), {"m5.large": ("0.1", "")}, "no spot price is an empty field")
        self.assertEqual(self.written("azure", "westeurope"), {"Standard_D4s_v5": ("0.23", "0.04")}, "no hosts, no zero prices")
        self.assertEqual([p.name for p in (self.out / "azure").iterdir()], ["westeurope.csv.gz"])
        sources = json.loads((self.out / "sources.json").read_text(encoding="utf-8"))
        self.assertEqual((sources["aws"]["date"], sources["gcp"]["date"], sources["gcp"]["gpuDate"]), ("2026-10-06", "2026-12-17", "2026-10-06"))

    def test_google_custom_machines_and_gpus(self):
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        central = self.written("gcp", "us-central1")
        self.assertEqual(central["custom:n2:cpu"][0], "0.0315", "a vCPU and 5% on top")
        self.assertEqual(central["custom:n2:ram"][0], "0.0042")
        self.assertEqual(central["gpu:nvidia-tesla-t4"], ("0.35", ""))
        self.assertNotIn("custom-1-7680-ext", central)
        self.assertEqual(self.written("gcp", "europe-west6")["custom:n2:cpu"], ("0.0315", ""), "no spot price, no spot rate")

    def test_the_same_prices_make_the_same_files(self):
        self.run_script()
        first = {path: path.read_bytes() for path in self.out.rglob("*") if path.is_file()}
        self.run_script()
        self.assertEqual(first, {path: path.read_bytes() for path in self.out.rglob("*") if path.is_file()})

    def test_a_price_unlike_the_second_table_stops_the_run(self):
        self.aws_check["m5.large"] = 0.12
        self.assert_stops("aws us-east-1 m5.large: 0.1, the second table has 0.12")

    def test_google_is_checked_too(self):
        self.google["n2-standard-8"]["us-central1"] = (0.5, 0.1)
        self.google["n2-highmem-8"]["us-central1"] = (0.7, 0.14)
        self.assert_stops("gcp us-central1 n2-standard-8")

    def test_a_price_unlike_the_other_regions_stops_the_run(self):
        self.rows[3] = opencost("AWS", "ap-south-1", "m5.large", node=0.01)
        self.assert_stops("aws ap-south-1 m5.large: 0.01, the median region has 0.1")

    def test_spot_unlike_on_demand_stops_the_run(self):
        self.rows.append(opencost("AWS", "eu-west-1", "m5.large", spot=True, node=0.2))
        self.rows.append(opencost("AWS", "eu-central-1", "m5.large", spot=True, node=0.0004))
        self.assert_stops("aws eu-west-1 m5.large: spot 0.2 against on-demand 0.1", "aws eu-central-1 m5.large: spot 0.0004")

    def test_a_source_that_lost_its_spot_prices_stops_the_run(self):
        self.assertEqual(self.run_script().returncode, 0)
        shutil.rmtree(self.out)  # with nothing to compare with either
        self.rows = [row for row in self.rows if row["properties"]["provider"] != "AWS" or row["properties"]["provisioning"] != "spot"]
        self.assert_stops("aws: no spot prices")

    def test_a_renamed_gpu_stops_the_run(self):
        self.rows[-1]["properties"]["labels"]["nvidia.com/gpu.product"] = "NVIDIA-T4"
        self.assert_stops("no prices of nvidia-tesla-t4")

    def test_an_exception_covers_its_own_check_only(self):
        """Standard_A8m_v2 of brazilsoutheast is kept against the median."""
        for region, price in (("a", 0.5), ("b", 0.5), ("c", 0.5), ("brazilsoutheast", 1.192)):
            self.rows.append(opencost("Azure", region, "Standard_A8m_v2", node=price))
        self.assertEqual(self.run_script().returncode, 0)
        self.assertEqual(self.written("azure", "brazilsoutheast")["Standard_A8m_v2"], ("1.192", ""))
        shutil.rmtree(self.out)
        self.rows.append(opencost("Azure", "brazilsoutheast", "Standard_A8m_v2", spot=True, node=50))
        self.assert_stops("spot 50 against on-demand 1.192")

    def test_a_changed_format_stops_the_run(self):
        self.rows[0]["prices"]["node"]["unit"] = "month"
        self.assert_stops("priced per 'month'")

    def test_an_unknown_provider_stops_the_run(self):
        self.rows.append(opencost("Oracle", "eu", "x", node=1))
        self.assert_stops("unknown provider 'Oracle'")

    def test_a_source_that_lost_regions_stops_the_run(self):
        self.assertEqual(self.run_script().returncode, 0)
        kept = self.written("aws", "ap-south-1")
        self.rows = [row for row in self.rows if row["properties"]["region"] != "ap-south-1"]
        proc = self.run_script()
        self.assertEqual(proc.returncode, 1)
        self.assertIn("aws: 3 regions, 4 the last time", proc.stderr)
        self.assertEqual(self.written("aws", "ap-south-1"), kept, "the last table stays")


if __name__ == "__main__":
    unittest.main()
