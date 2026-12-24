# Astribot Gateway layout

The shared Gateway registers routes and provides authentication, response formatting and clients. Astribot's cluster provisioning and SSH join workflows live in `apps/rlark/astribot/provisioning/workflow`. Station observations and robot controls live in `stations`; the station network's resources live in `stationresource`, node identity and reports in `stationidentity`, join codes in `nodeadmission` and the clients of Station API in `stationclient`. Storage declaration, validation and rendering live in `storageconfig`, and registry image metadata lives in `registry`.

The extraction retains the established API routes and does not require a data migration. Gateway and workflow regression tests exercise the same entry points and response contracts.
