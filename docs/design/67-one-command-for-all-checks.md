## 67. One command for all checks (agent/scripts/check.py)

`python3 -I agent/scripts/check.py` runs formatting, vet, the Windows build, the GUI files, the Worker and all Go tests side by
side, then 160 random sync histories: about a minute on 40 cores. The packages whose tests mostly wait (engine, doctor,
localui) are built once and spread over several processes; the number of tests that ran must equal the number listed, so
a crash cannot hide tests. `--e2e "<names>"` adds scenarios, `--full` all of them and 640 histories, `--release` also the
soak test (section 66). The stages run one after the other because the scenarios have deadlines. A green run deletes its
work directory; a failed one keeps it. `docs/MAP.md` says where things are.
