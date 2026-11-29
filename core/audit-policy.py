"""Print every Cargo Audit finding; reject fixable high/critical advisories."""
import json
import sys

from cvss import CVSS2, CVSS3, CVSS4

with open(sys.argv[1], encoding="utf-8") as handle:
    result = json.load(handle)
findings = result["vulnerabilities"]["list"]
exceptions = {}
# File format: advisory ID, a tab, and a reviewable reason.
with open(sys.argv[2], encoding="utf-8") as handle:
    for line in handle:
        if line.strip() and not line.lstrip().startswith("#"):
            advisory, reason = line.rstrip().split("\t", 1)
            if not reason.strip() or advisory in exceptions:
                raise ValueError(f"invalid exception: {advisory}")
            exceptions[advisory] = reason

failed = False
for item in findings:
    advisory = item["advisory"]
    identity = advisory["id"]
    vector = advisory.get("cvss")
    score = None
    if vector:
        parser = CVSS4 if vector.startswith("CVSS:4.0/") else CVSS3 if vector.startswith("CVSS:3.") else CVSS2
        score = parser(vector.removeprefix("CVSS:2.0/")).scores()[0]
    patched = item["versions"]["patched"]
    reason = exceptions.get(identity)
    print(f"{identity} {advisory['package']}: CVSS={score}, patched={patched}, exception={reason}")
    if score is not None and score >= 7.0 and patched and not reason:
        failed = True

for kind, items in result.get("warnings", {}).items():
    for item in items:
        print(f"{kind}: {item.get('package')}; advisory={item.get('advisory')}")
print(f"Rust findings: {len(findings)}; fixable high/critical gate: {'FAIL' if failed else 'PASS'}")
raise SystemExit(int(failed))
