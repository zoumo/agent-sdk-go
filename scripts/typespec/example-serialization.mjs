// TypeSpec 1.17 has no built-in JSON serializer for user-defined bytes constructors.
export const exampleSerialization = {
  serializeScalarValue(value, _type, _encoding, serializeDefault) {
    const { scalar } = value;
    if (scalar.namespace?.namespace?.name === "AgentSDK" && scalar.namespace.name === "Examples"
        && scalar.name === "ExampleBytes" && value.value.name === "fromBase64") {
      const encoded = value.value.args[0].value;
      if (Buffer.from(encoded, "base64").toString("base64") !== encoded) {
        throw new Error("ExampleBytes requires standard padded Base64");
      }
      return encoded;
    }
    return serializeDefault();
  },
};
