"""Negative test — license exemptions need real calendar dates."""

# expect: must be a YYYY-MM-DD date

import forge

exemption = forge.LicenseExemption {package = "ghostscript", reason = "bought", expires = "2027-02-31"}
