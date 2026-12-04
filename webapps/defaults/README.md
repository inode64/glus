# Definitions shipped with glus webapps

The format is described in [docs/webapps.md](../../docs/webapps.md).

Each file covers one package, and is named after it: `www-apps/nextcloud.yml`
for `www-apps/nextcloud`, whose copies `webapp-config` knows as `nextcloud`. A
comment says what the application needs after an update, and why.

A system adds its own definitions in `/etc/portage/webapps.d`, laid out the
same way: `/etc/portage/webapps.d/www-apps/nextcloud.yml` adds to the shipped
one, whose lists come first.
