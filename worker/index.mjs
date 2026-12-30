export default {
  async email(message, env) {
    const target = new URL("/incoming", env.GATEWAY_URL);
    if (target.protocol !== "https:") throw new Error("HTTPS required");
    target.searchParams.set("from", message.from);
    target.searchParams.set("to", message.to);
    const response = await fetch(target, {
      method: "POST",
      redirect: "error",
      headers: {
        Authorization: "Bearer " + env.WORKER_KEY,
        "Content-Type": "message/rfc822",
      },
      body: message.raw,
    });
    if (response.status === 404) return message.setReject("Unknown recipient");
    if ([413, 422].includes(response.status)) return message.setReject("Invalid message");
    if (response.status !== 204) throw new Error("Ingestion failed: " + response.status);
  },
};
