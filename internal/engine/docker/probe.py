# The firewall probe hangar runs in a container on the runner network. It takes
# a JSON plan as its one argument and prints one JSON result a line for each
# target: whether a connection reached it, was refused by it, timed out, or
# found it unreachable.
import errno
import json
import socket
import sys
import threading
import urllib.error
import urllib.request

plan = json.loads(sys.argv[1])
timeout = plan["timeout"]
lock = threading.Lock()


def report(name, outcome, detail):
    with lock:
        print(json.dumps({"name": name, "outcome": outcome, "detail": detail}), flush=True)


def classify(err):
    # TimeoutError first: it is an OSError, and a dropped packet ends as one.
    if isinstance(err, TimeoutError):
        return "timeout"
    if isinstance(err, ConnectionRefusedError):
        return "refused"
    if isinstance(err, OSError) and err.errno in (errno.EHOSTUNREACH, errno.ENETUNREACH):
        return "unreachable"
    return "failed"


def connect(target):
    try:
        socket.create_connection((target["address"], target["port"]), timeout=timeout).close()
        report(target["name"], "reached", "connected")
    except Exception as err:
        report(target["name"], classify(err), str(err))


def fetch(target):
    try:
        with urllib.request.urlopen(target["url"], timeout=timeout) as response:
            report(target["name"], "reached", "HTTP %d" % response.status)
    except urllib.error.HTTPError as err:
        report(target["name"], "reached", "HTTP %d" % err.code)
    except urllib.error.URLError as err:
        report(target["name"], classify(err.reason), str(err.reason))
    except Exception as err:
        report(target["name"], classify(err), str(err))


threads = [threading.Thread(target=fetch, args=(t,)) for t in plan["reach"]]
threads += [threading.Thread(target=connect, args=(t,)) for t in plan["block"]]
for thread in threads:
    thread.start()
for thread in threads:
    thread.join()
