## 7. EU storage
- R2 bucket created with `--jurisdiction eu` (the binding needs `jurisdiction = "eu"`).
- D1 database created with `--jurisdiction eu`.
- Durable Objects through `env.PROFILE_DO.jurisdiction("eu")`.
- **No KV** (it has no EU jurisdiction).
- Logs: no content is ever logged, only ids and sizes.

