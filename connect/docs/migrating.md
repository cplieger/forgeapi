# Upgrading

This page lists, newest first, what each breaking change of connect asks you to change, and the edits a consumer makes for it. To find the steps between your pin and the new one, run `git diff connect/<your tag>..connect/<new tag> -- connect/docs/migrating.md`, and do the edits it adds oldest first.

## Four connect rows move onto httpwire's reserved verbs

connect now requires `github.com/cplieger/go/httpwire` `v1.0.0-dev.60`, `github.com/cplieger/go/wiregen/v3` `v3.0.0-dev.55` and `github.com/cplieger/go/httpserver/v3` `v3.0.0-dev.40`. httpwire, from `v1.0.0-dev.56`, holds a row whose name ends in a reserved verb to that verb's shape, and refuses any other verb on a `PUT` or `DELETE` row. Four of connect's rows broke that rule. Three take new names, and two of those new paths with them; `forge.device.cancel` keeps its name and becomes a `POST` on a new path. Their bodies, answers, codes and access, the wire types and the `Connector` methods are unchanged.

| Before | After | Method and path, under the table's `Prefix` |
| --- | --- | --- |
| `forge.save`, `connect.RowSave` | `forge.connect`, `connect.RowConnect` | `POST /forges/connect`, was `POST /forges/save` |
| `forge.remove`, `connect.RowRemove` | `forge.delete`, `connect.RowDelete` | `DELETE /forges/{key}?version=`, unchanged |
| `forge.device.start`, `connect.RowDeviceStart` | `forge.device.begin`, `connect.RowDeviceBegin` | `POST /forges/devices/begin`, was `POST /forges/devices/start` |
| `forge.device.cancel`, `connect.RowDeviceCancel` | unchanged | `POST /forges/devices/{handle}/cancel`, was `DELETE /forges/devices/{handle}` |

### Edits, in order

1. Take httpwire's own steps from your version to `v1.0.0-dev.60`, wiregen's to `v3.0.0-dev.55` and httpserver's to `v3.0.0-dev.40`, each in that module's `docs/migrating.md`.
2. Rename `connect.RowSave`, `connect.RowRemove` and `connect.RowDeviceStart` in your `AdapterUse`'s `Mount` or `Skip` to `connect.RowConnect`, `connect.RowDelete` and `connect.RowDeviceBegin`, and any row name you wrote as text the same way.
3. Drop a `forge` entry from your `Table.Areas`: connect's adapter now describes its `forge` area, and httpwire refuses an area described twice.
4. Regenerate your document, reference and client. The three renamed rows' operation ids and the client's names for them follow the new row names, such as `forge.save` becoming `forge.connect` and `forgeSave` becoming `forgeConnect`; `forge.device.cancel` keeps its operation id and client names, and each row of the `forge` area now carries the `forge` tag.
5. Point a hand-written client at the new paths and send `forge.device.cancel` as a `POST` with no body. The old paths and the `DELETE` of a handle now answer `not_found` or `method_not_allowed`.
