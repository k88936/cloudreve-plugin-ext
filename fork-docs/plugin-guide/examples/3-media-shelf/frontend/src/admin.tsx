import { useEffect, useState } from "react";
import {
  definePlugin,
  DenseFilledTextField,
  getPluginSdk,
  mui,
  SavingFloat,
  SettingForm,
  SettingSection,
  SettingSectionContent,
} from "@cloudreve/plugin-sdk";

interface Settings {
  greeting: string;
}

const { Alert, Box } = mui;

const MediaShelfSettings = () => {
  const sdk = getPluginSdk();
  const [values, setValues] = useState<Settings>({ greeting: "" });
  const [saved, setSaved] = useState<Settings>({ greeting: "" });
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    sdk
      .request<Settings>(`/plugin/${sdk.pluginId}/settings`)
      .then((res) => {
        setValues(res);
        setSaved(res);
      })
      .catch((err) => setError(String(err?.message ?? err)))
      .finally(() => setLoading(false));
  }, [sdk]);

  const dirty = JSON.stringify(values) !== JSON.stringify(saved);

  const submit = () => {
    setSaving(true);
    setError("");
    sdk
      .request<Settings>(`/plugin/${sdk.pluginId}/settings`, {
        method: "PUT",
        body: JSON.stringify(values),
      })
      .then((res) => {
        setValues(res);
        setSaved(res);
      })
      .catch((err) => setError(String(err?.message ?? err)))
      .finally(() => setSaving(false));
  };

  return (
    <>
      {error && (
        <Box sx={{ mb: 2 }}>
          <Alert severity="error">{error}</Alert>
        </Box>
      )}
      <SettingSection>
        <SettingSectionContent>
          <SettingForm title="Greeting" lgWidth={12}>
            <DenseFilledTextField
              fullWidth
              disabled={loading}
              value={values.greeting}
              onChange={(e) => setValues({ ...values, greeting: e.target.value })}
              helperText="Stored by the plugin on the server."
            />
          </SettingForm>
        </SettingSectionContent>
      </SettingSection>
      <SavingFloat in={dirty} submitting={saving} revert={() => setValues(saved)} submit={submit} disabled={loading} />
    </>
  );
};

export default definePlugin(MediaShelfSettings);
