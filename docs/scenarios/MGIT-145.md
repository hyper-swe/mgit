# MGIT-145: a guest base pull tries a passing failure again

## What happens

1. A user, or CI, runs `mgit sandbox base from <image>`.
2. The registry answers one request with a server error, or the connection drops while a layer is downloading.

Before this change the whole pull failed. Now the request is tried again, up to four attempts with waits of 2, 4 and 8 seconds, and each retry is printed. When every attempt fails, the pull ends with `gave up after 4 attempts, which reads as a registry or network outage` and the last cause. An answer such as `404` or `403` is final at once. Canceling the command ends a wait.

## What a failed download leaves behind

Nothing a later run would accept. A layer is downloaded to a temporary file beside the base being composed, and extracted only after its digest matches the manifest, so an attempt that failed has put nothing into the base. The file is removed afterwards. When a pull fails, mgit discards the tree it was composing; a tree enters the base cache only after a pull that succeeded. A pull that is killed, not failed, can leave a `.layer-*.download` file in the cache's `staging/` directory. mgit never accepts it as a base.

## How it is checked

The tests use a local test registry that can answer with an error status, drop the connection, cut a download short, or send other bytes. They check the retry lines, the number of attempts, that bytes from a wrong download never appear in the base, that nothing is left beside the base after the last attempt, and that canceling ends a wait. They also spoil the manifest, the image config and the token request, and check that each is tried again. On Linux, a layer file that takes no bytes (`/dev/full`) ends the pull after one request. The tests do not call a public registry.
