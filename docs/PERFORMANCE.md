# Performance and soak status

No 24-hour or 72-hour phone-connected soak was run for this release. Idle RSS,
peak RSS, CPU, and multi-day cache growth therefore remain **unmeasured**; no
estimates are presented as measurements. The owner should run and record the
following before a production deployment:

1. Leave an idle linked instance running for 24 hours; record RSS, CPU, and
   data-directory size at start and end.
2. Receive 50 images and 5 short videos; record peak RSS and data-directory
   size while media caching is enabled.
3. Keep the instance running for 48–72 hours and verify expired files/rows are
   removed and disk use stays under configured limits.
4. Send 100 messages in one minute to a test group and observe queue depth,
   goroutine count, RSS, and console output.
5. Repeat under the target panel memory limit with `GOMEMLIMIT` set near 80%
   of that limit; confirm the process remains responsive and is not OOM-killed.

With `--debug`, pprof is available only on `127.0.0.1:6060`. For a remote
instance, use a trusted SSH tunnel or collect profiles locally; do not bind the
profiler to a public interface. Record host limits and the exact Wagopher
version alongside any measurements.
