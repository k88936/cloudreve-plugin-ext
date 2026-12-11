import { useCallback, useEffect, useMemo, useState } from "react";
import type { CSSProperties } from "react";
import {
  defaultPath,
  definePlugin,
  fileExtension,
  FileType,
  FmIndexContext,
  GridFile,
  ImageViewer,
  navigateReconcile,
  refreshFileList,
  setTargetPath,
  useAppDispatch,
  useAppSelector,
} from "@cloudreve/plugin-sdk";
import type { FileResponse } from "@cloudreve/plugin-sdk";

const FM_INDEX = 0;
const EMPTY_FILES: FileResponse[] = [];
const IMAGE_EXTS = new Set(["png", "jpg", "jpeg", "gif", "webp", "bmp", "avif", "svg", "heic"]);

type Mode = "images" | "all";

const buttonStyle = (active: boolean): CSSProperties => ({
  padding: "4px 10px",
  borderRadius: 6,
  border: "1px solid #8884",
  background: active ? "#1976d2" : "transparent",
  color: active ? "#fff" : "inherit",
  cursor: "pointer",
  font: "inherit",
});

const MediaShelf = () => {
  const dispatch = useAppDispatch();
  const siteTitle = useAppSelector((state) => state.siteConfig.basic.config.title);
  const files = useAppSelector((state) => state.fileManager[FM_INDEX]?.list?.files ?? EMPTY_FILES);
  const loading = useAppSelector((state) => state.fileManager[FM_INDEX]?.loading);
  const currentPath = useAppSelector((state) => state.fileManager[FM_INDEX]?.path);
  const [mode, setMode] = useState<Mode>("images");

  const loadPath = useCallback(
    async (path: string) => {
      await dispatch(setTargetPath(FM_INDEX, path));
      await dispatch(navigateReconcile(FM_INDEX));
    },
    [dispatch],
  );

  useEffect(() => {
    void loadPath(defaultPath);
  }, [loadPath]);

  const visible = useMemo(() => {
    if (mode === "all") {
      return files;
    }
    return files.filter(
      (file) => file.type === FileType.file && IMAGE_EXTS.has(fileExtension(file.name) ?? ""),
    );
  }, [files, mode]);

  return (
    <div style={{ padding: 16, fontFamily: "Roboto, sans-serif" }}>
      <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap", marginBottom: 16 }}>
        <div style={{ flexGrow: 1, minWidth: 220 }}>
          <h2 style={{ margin: 0, fontSize: 20 }}>{siteTitle ? `${siteTitle} - Media Shelf` : "Media Shelf"}</h2>
          <div style={{ opacity: 0.7, fontSize: 13, marginTop: 4 }}>
            {currentPath ?? defaultPath} · {files.length} items
          </div>
        </div>
        <button style={buttonStyle(mode === "images")} onClick={() => setMode("images")}>
          Images
        </button>
        <button style={buttonStyle(mode === "all")} onClick={() => setMode("all")}>
          All
        </button>
        <button style={buttonStyle(false)} disabled={loading} onClick={() => void loadPath(defaultPath)}>
          Root
        </button>
        <button style={buttonStyle(false)} disabled={loading} onClick={() => void dispatch(refreshFileList(FM_INDEX))}>
          Refresh
        </button>
      </div>

      <FmIndexContext.Provider value={FM_INDEX}>
        {visible.length > 0 ? (
          <div
            style={{
              display: "grid",
              gridTemplateColumns: "repeat(auto-fill, minmax(190px, 1fr))",
              gap: 16,
            }}
          >
            {visible.map((file, index) => (
              <GridFile key={file.id} file={file} index={index} showThumb />
            ))}
          </div>
        ) : (
          <div style={{ textAlign: "center", opacity: 0.7, padding: "64px 0" }}>
            {loading ? "Loading..." : "No matching files in this folder."}
          </div>
        )}
        <ImageViewer />
      </FmIndexContext.Provider>
    </div>
  );
};

export default definePlugin(MediaShelf);
