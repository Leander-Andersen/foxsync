## 65. Test suite speed

`e2e-all.sh` applies the database migrations once per run and copies that state for every scenario, builds each old
agent version once per run (`old_agent`), calls wrangler directly instead of through npx, publishes test releases in
one process per version (`scripts/r2put.mjs`) and uses half the cores as lanes (at most 20). Long scenarios have
independent parts that run side by side as `<name>:<part>` (`E2E_PART`); without it a scenario runs all its parts.
Engine tests run in parallel; tests that change the environment, a package variable (`asOld`) or rely on a
once-per-process note stay sequential.

