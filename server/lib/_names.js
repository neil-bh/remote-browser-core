// The three configurable names. bin/rbv loads them from ~/.config/rbv/config and exports them (the environment
// wins); these defaults cover a lib run directly with node.
const agentName = () => process.env.RBV_AGENT_NAME || 'Agent';
// the agent inside a sentence: "the agent" until it has a name of its own
const agentPhrase = () => (agentName() === 'Agent' ? 'the agent' : agentName());
const userName = () => process.env.RBV_USER_NAME || 'the user';
const serverHint = () => process.env.RBV_SERVER_HINT || 'user@your-server';

module.exports = { agentName, agentPhrase, userName, serverHint };
