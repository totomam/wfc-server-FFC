#!/usr/bin/python3 -IS
"""Runs the battle bot's AI (argv) on the connection in fd 0 and ends it when the connection closes, also when it hangs.
Main process of ffc-bot-ai@.service: when it exits, systemd clears the rest of the unit."""
import os, select, signal, sys, time
pid = os.fork()
if pid == 0:
    os.execv(sys.argv[1], sys.argv[1:])
os.close(1)
poll = select.poll()
poll.register(0, select.POLLRDHUP)  # POLLHUP and POLLERR always count
end = None
while True:
    if os.waitpid(pid, os.WNOHANG)[0]:
        sys.exit(0)
    if end is None:
        if poll.poll(500):
            end = time.monotonic() + 2  # a healthy AI goes by itself
    elif time.monotonic() > end:
        os.kill(pid, signal.SIGKILL)
        os.waitpid(pid, 0)
        sys.exit(0)
    else:
        time.sleep(0.1)
