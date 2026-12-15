#!/bin/bash
# RemoteAdmin build script
# Builds: linux binary, RPM (РЕД ОС 8), .deb (Astra/Debian), AppImage, source tarball
#
# Portable by default: works on a standard machine with
#   go, pkg-config, libgtk-3-dev, libvte-2.91-dev, rpm, squashfs-tools, dpkg-deb
# Sandbox-specific paths (~/rpmroot, ~/gtkroot, ~/env.sh) are used only if present.
#
# Env overrides:
#   OUT       — output dir (default: dist)
#   BUILDDIR  — rpmbuild/staging dir (default: .build)
#   GTKLIB    — GTK3 lib dir to bundle into AppImage (auto-detected)
set -e
cd "$(dirname "$0")/.."
# v1.20.0: версия выводится из cmd/remoteadmin/version.go — раньше VERSION
# обновлялся вручную и при забытой правке пакеты собирались со старым номером
export VERSION=$(sed -n 's/^const AppVersion = "\(.*\)"/\1/p' cmd/remoteadmin/version.go)
if [ -z "$VERSION" ]; then echo "не удалось определить версию из cmd/remoteadmin/version.go"; exit 1; fi
export RELEASE=1
export PKGNAME=remoteadmin
export OUT=${OUT:-dist}
export BUILDDIR=${BUILDDIR:-$PWD/.build}
mkdir -p "$OUT"

source "$HOME/env.sh" 2>/dev/null || true
export GOFLAGS=-mod=vendor

# sandbox rpm toolkit takes precedence if it exists
if [ -d "$HOME/rpmroot/usr/bin" ]; then export PATH="$HOME/rpmroot/usr/bin:$PATH"; fi

# GTK3 runtime lib dir for AppImage bundling
if [ -z "$GTKLIB" ]; then
  if [ -d "$HOME/gtkroot/usr/lib/x86_64-linux-gnu" ]; then
    GTKLIB="$HOME/gtkroot/usr/lib/x86_64-linux-gnu"
  else
    GTKLIB="/usr/lib/x86_64-linux-gnu"
  fi
fi
export GTKLIB

echo "== 1. Icon =="
go run scripts/genicon.go icon.png 2>/dev/null || go run scripts/genicon.go /tmp/icon.png
[ -f icon.png ] || cp assets/icon.png icon.png

echo "== 2. Binary =="
CGO_ENABLED=1 go build -trimpath -ldflags "-s -w" -o remoteadmin ./cmd/remoteadmin

echo "== 3. RPM =="
rm -rf "$BUILDDIR"/{BUILD,BUILDROOT,RPMS,SOURCES,SPECS,SRPMS}
mkdir -p "$BUILDDIR"/{BUILD,BUILDROOT,RPMS,SOURCES,SPECS,SRPMS}
TARBALL="$PKGNAME-$VERSION.tar.gz"
BASE="$(basename $PWD)"
# Тарбол пишем во временный файл ВНЕ каталога репозитория: иначе tar может
# прочитать сам себя (BUILDDIR по умолчанию $PWD/.build внутри репо).
# Excludes строятся от фактического имени каталога (локально remoteadmin, в CI RemoteAdmin).
TMPBALL=$(mktemp "${TMPDIR:-/tmp}/${PKGNAME}-src.XXXXXX.tar.gz")
tar --exclude="$BASE/.git" --exclude="$BASE/remoteadmin" --exclude="$BASE/icon.png" \
    --exclude="$BASE/.build" --exclude="$BASE/dist" --exclude="$BASE/dist[0-9]*" \
    --exclude="$BASE/manual_src" --exclude="$BASE/node_modules" \
    --transform "s|^[^/]*|remoteadmin-${VERSION}|" \
  -czf "$TMPBALL" -C .. "$BASE"
mv "$TMPBALL" "$BUILDDIR/SOURCES/$TARBALL"
RPMB=rpmbuild
RPMOPTS=""
# NB: RPM 4.20 игнорирует --define _rpmconfigdir — работает только переменная
# окружения RPM_CONFIGDIR (см. CONTEXT.md).
if [ -d "$HOME/rpmroot/usr/lib/rpm" ]; then
  export RPM_CONFIGDIR="$HOME/rpmroot/usr/lib/rpm"
  RPMOPTS=""
  RPLD="LD_LIBRARY_PATH=$HOME/rpmroot/usr/lib/x86_64-linux-gnu:$HOME/gtkroot/usr/lib/x86_64-linux-gnu"
else
  RPLD=""
fi
mkdir -p "$BUILDDIR/rpmdb"
eval "$RPLD $RPMB -ba --define \"_topdir $BUILDDIR\" --define \"_dbpath $BUILDDIR/rpmdb\" $RPMOPTS \
  --define \"pkgname $PKGNAME\" --define \"version $VERSION\" --define \"release $RELEASE\" \
  packaging/rpm/remoteadmin.spec"
RPM=$(ls "$BUILDDIR"/RPMS/x86_64/${PKGNAME}-${VERSION}-*.x86_64.rpm | head -1)
cp "$RPM" "$OUT/"
echo "RPM: $RPM"

echo "== 4. DEB =="
DEBDIR="$BUILDDIR/debroot"
rm -rf "$DEBDIR"; mkdir -p "$DEBDIR/DEBIAN" \
  "$DEBDIR/usr/bin" \
  "$DEBDIR/usr/share/applications" \
  "$DEBDIR/usr/share/icons/hicolor/128x128/apps" \
  "$DEBDIR/usr/share/doc/$PKGNAME"
install -m755 remoteadmin "$DEBDIR/usr/bin/remoteadmin"
install -m644 icon.png "$DEBDIR/usr/share/icons/hicolor/128x128/apps/remoteadmin.png"
cat > "$DEBDIR/usr/share/applications/remoteadmin.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=RemoteAdmin
GenericName=SSH bulk host manager
Comment=SSH-менеджер группы хостов
Exec=remoteadmin
Icon=remoteadmin
Terminal=false
Categories=Network;System;RemoteAccess;
Keywords=ssh;admin;remote;hosts;
EOF
cat > "$DEBDIR/DEBIAN/control" <<EOF
Package: remoteadmin
Version: $VERSION
Section: net
Priority: optional
Architecture: amd64
Depends: libgtk-3-0, libgdk-pixbuf-2.0-0, libvte-2.91-0, openssh-client
Recommends: notify-send | libnotify-bin
Maintainer: RemoteAdmin <admin@remoteadmin.local>
Description: Современный SSH-менеджер группы хостов
 Бескаркасное GTK3-приложение для массового управления хостами по SSH:
 playbook-задачи, шаблоны, цепочки с rollback, мониторинг CPU/RAM/дисков,
 двухпанельный SFTP-менеджер, мульти-терминал (ClusterSSH), импорт/экспорт
 Ansible inventory, отчёты HTML/CSV. Пароли шифруются AES-256-GCM,
 проверяются ключи хостов (known_hosts).
EOF
cat > "$DEBDIR/DEBIAN/postinst" <<'EOF'
#!/bin/sh
set -e
if command -v update-desktop-database >/dev/null 2>&1; then update-desktop-database -q || true; fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true; fi
exit 0
EOF
chmod 755 "$DEBDIR/DEBIAN/postinst"
echo "This is RemoteAdmin $VERSION — modern SSH bulk host manager." > "$DEBDIR/usr/share/doc/$PKGNAME/changelog"
echo "См. /usr/share/doc/remoteadmin/README" >> "$DEBDIR/usr/share/doc/$PKGNAME/changelog"
DEB="$OUT/${PKGNAME}_${VERSION}_amd64.deb"
dpkg-deb --build --root-owner-group "$DEBDIR" "$DEB" 2>&1 | tail -1
echo "DEB: $DEB"

echo "== 5. AppImage =="
APPDIR="$BUILDDIR/appimage/RemoteAdmin.AppDir"
rm -rf "$BUILDDIR/appimage"; mkdir -p "$APPDIR/usr/bin" "$APPDIR/usr/share/icons/hicolor/128x128/apps" "$APPDIR/usr/share/applications"
install -m755 remoteadmin "$APPDIR/usr/bin/remoteadmin"
install -m644 icon.png "$APPDIR/usr/share/icons/hicolor/128x128/apps/remoteadmin.png"
install -m644 icon.png "$APPDIR/remoteadmin.png"
cat > "$APPDIR/usr/share/applications/remoteadmin.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=RemoteAdmin
GenericName=SSH bulk host manager
Comment=SSH-менеджер группы хостов
Exec=remoteadmin
Icon=remoteadmin
Terminal=false
Categories=Network;System;RemoteAccess;
EOF
cp "$APPDIR/usr/share/applications/remoteadmin.desktop" "$APPDIR/remoteadmin.desktop"
# AppRun: bundle GTK3 libs + launch
cat > "$APPDIR/AppRun" <<'EOF'
#!/bin/bash
# RemoteAdmin AppRun: portable GTK3 runtime
SELF="$(readlink -f "$0")"
DIR="${SELF%/*}"
export APPDIR="$DIR"
LD="$DIR/usr/lib"
export LD_LIBRARY_PATH="$LD:${LD_LIBRARY_PATH}"
export GTK_PATH="$LD/gtk-3.0"
export GDK_PIXBUF_MODULE_FILE="$DIR/usr/lib/gdk-pixbuf-2.0/2.10.0/loaders.cache"
export GI_TYPELIB_PATH="$LD/girepository-1.0"
export XDG_DATA_DIRS="$DIR/usr/share:${XDG_DATA_DIRS}:/usr/share"
exec "$DIR/usr/bin/remoteadmin" "$@"
EOF
chmod 755 "$APPDIR/AppRun"
# bundle libs
mkdir -p "$APPDIR/usr/lib"
RPATH="$GTKLIB"
for lib in libgtk-3.so.0 libgdk-3.so.0 libgdk_pixbuf-2.0.so.0 libgio-2.0.so.0 \
           libgobject-2.0.so.0 libglib-2.0.so.0 libgmodule-2.0.so.0 \
           libpango-1.0.so.0 libpangocairo-1.0.so.0 libpangoft2-1.0.so.0 \
           libcairo.so.2 libcairo-gobject.so.2 libatk-1.0.so.0 libatk-bridge-2.0.so.0 \
           libepoxy.so.0 libharfbuzz.so.0 libharfbuzz-subset.so.0 libharfbuzz-gobject.so.0 \
           libfontconfig.so.1 libfreetype.so.6 libpixman-1.so.0 libpng16.so.16 \
           libxcb.so.1 libxcb-shm.so.0 libxcb-render.so.0 libxkbcommon.so.0 \
           libxkbcommon-x11.so.0 libX11.so.6 libXext.so.6 libXrender.so.1 libXcursor.so.1 \
           libXrandr.so.2 libXinerama.so.1 libXfixes.so.3 libXi.so.6 libXcomposite.so.1 \
           libXdamage.so.1 libwayland-client.so.0 libwayland-cursor.so.0 libwayland-egl.so.1 \
           libfribidi.so.0 libthai.so.0 libdatrie.so.1 libgraphite2.so.3 \
           libjpeg.so.62 libtiff.so.6 libwebp.so.7 libwebpdemux.so.2 libwebpmux.so.3 \
           libzstd.so.1 libbrotlidec.so.1 libbrotlicommon.so.1 liblzma.so.5 libexpat.so.1 \
           libatspi.so.0 libdbus-1.so.3 libcloudproviders.so.0 libcolord.so.2 liblcms2.so.2 \
           libdeflate.so.0 libjbig.so.0 liblerc.so.4 libsharpyuv.so.0 libavif.so.16 \
           libdav1d.so.7 libaom.so.3 libgav1.so.1 libyuv.so.0 librsvg-2.so.2 libcroco-0.6.so.3 \
           libxml2.so.2 libmount.so.1 libblkid.so.1 libselinux.so.1 libpcre2-8.so.0 \
           libffi.so.8 libjson-glib-1.0.so.0 libpsl.so.5 libnghttp2.so.14 libssh2.so.1; do
  [ -f "$RPATH/$lib" ] && cp -fL "$RPATH/$lib" "$APPDIR/usr/lib/" 2>/dev/null || true
done
# gtk engines/gio modules/pixbuf loaders
cp -r "$RPATH/gtk-3.0" "$APPDIR/usr/lib/" 2>/dev/null || true
cp -r "$RPATH/gio" "$APPDIR/usr/lib/" 2>/dev/null || true
mkdir -p "$APPDIR/usr/lib/gdk-pixbuf-2.0/2.10.0"
cp -r "$RPATH/gdk-pixbuf-2.0/2.10.0/loaders" "$APPDIR/usr/lib/gdk-pixbuf-2.0/2.10.0/" 2>/dev/null || true
PQB=$(command -v gdk-pixbuf-query-loaders || echo "$HOME/gtkroot/usr/bin/gdk-pixbuf-query-loaders")
LD_LIBRARY_PATH="$APPDIR/usr/lib" "$PQB" "$APPDIR"/usr/lib/gdk-pixbuf-2.0/2.10.0/loaders/*.so 2>/dev/null | sed "s|$APPDIR/usr/lib/gdk-pixbuf-2.0/2.10.0/loaders/||g" > "$APPDIR/usr/lib/gdk-pixbuf-2.0/2.10.0/loaders.cache" || true
# glib schemas + icons minimal
mkdir -p "$APPDIR/usr/share/glib-2.0/schemas"
GLIBSHARE="/usr/share/glib-2.0/schemas"
[ -d "$HOME/gtkroot/usr/share/glib-2.0/schemas" ] && GLIBSHARE="$HOME/gtkroot/usr/share/glib-2.0/schemas"
cp -f "$GLIBSHARE/"*.xml "$APPDIR/usr/share/glib-2.0/schemas/" 2>/dev/null || true
GCS=$(command -v glib-compile-schemas || echo "$HOME/gtkroot/usr/bin/glib-compile-schemas")
( cd "$APPDIR/usr/share/glib-2.0/schemas" && "$GCS" . 2>/dev/null ) || true
mkdir -p "$APPDIR/usr/share/icons/hicolor/16x16/status" "$APPDIR/usr/share/icons/Adwaita/16x16/status"
ICONSHARE="/usr/share/icons"
[ -d "$HOME/gtkroot/usr/share/icons" ] && ICONSHARE="$HOME/gtkroot/usr/share/icons"
[ -d "$ICONSHARE" ] && cp -rn "$ICONSHARE/"* "$APPDIR/usr/share/icons/" 2>/dev/null || true
# runtime for AppImage
RUNTIME="$BUILDDIR/appimage/runtime"
if [ ! -f "$RUNTIME" ]; then
  curl -sL --max-time 120 -o "$RUNTIME" https://github.com/AppImage/AppImageKit/releases/download/continuous/runtime-x86_64 || true
fi
SQFS="$BUILDDIR/appimage/remoteadmin.squashfs"
MK=mksquashfs
command -v $MK >/dev/null 2>&1 || MK=""
if [ -n "$MK" ] && [ -f "$RUNTIME" ]; then
  "$MK" "$APPDIR" "$SQFS" -comp xz -root-owned -noappend -quiet 2>&1 | tail -1
  cat "$RUNTIME" "$SQFS" > "$OUT/RemoteAdmin-$VERSION-x86_64.AppImage"
  chmod +x "$OUT/RemoteAdmin-$VERSION-x86_64.AppImage"
  echo "AppImage: $OUT/RemoteAdmin-$VERSION-x86_64.AppImage"
else
  echo "AppImage: SKIP (нет mksquashfs или runtime)"
fi

echo "== 6. Source tarball =="
TMPBALL=$(mktemp "${TMPDIR:-/tmp}/${PKGNAME}-src.XXXXXX.tar.gz")
tar --exclude="$BASE/.git" --exclude="$BASE/remoteadmin" --exclude="$BASE/icon.png" \
    --exclude="$BASE/.build" --exclude="$BASE/dist" --exclude="$BASE/dist[0-9]*" \
    --exclude="$BASE/manual_src" --exclude="$BASE/node_modules" \
    --transform "s|^[^/]*|remoteadmin-${VERSION}|" -czf "$TMPBALL" -C .. "$BASE"
mv "$TMPBALL" "$OUT/${PKGNAME}-${VERSION}-source.tar.gz"
echo "SRC: $OUT/${PKGNAME}-${VERSION}-source.tar.gz"

echo "== DONE =="
ls -la "$OUT" | grep -E "rpm|deb|AppImage|tar.gz"
