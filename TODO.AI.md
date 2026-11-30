# TODO

- Preserve drop-in precedence during area migration by leaving any drop-in
  that defines a moved ordinary-area path untouched and omitting that path
  from generated area files (AI.md:8137).
- Declare the paste resource type and immutable canonical ID in IDEA.md, then
  validate and enforce operator GeoIP content restrictions before visitor-
  controlled choices (AI.md:31930, 32050).
- Embed and send the `maintenance_recovered` email when an operator restart
  exits maintenance mode (AI.md:30722).
- Migrate encrypted legacy DNS credentials without writing plaintext, and
  preserve invalid legacy values with degraded configuration health
  (AI.md:8175).
- Migrate legacy `server.schedule.{id}` values into scheduler task schedules,
  preserving unknown or malformed source values in the backup
  (AI.md:8150).
- Reject malformed non-empty `server.token` configuration at startup with a
  redacted error while preserving the configured value (AI.md:12627, 17167).
