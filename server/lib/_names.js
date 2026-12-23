// The three configurable names. bin/rbv loads them from ~/.config/rbv/config and exports them (the environment
// wins); these defaults cover a lib run directly with node.
const agentName = () => process.env.RBV_AGENT_NAME || 'Agent';
const userName = () => process.env.RBV_USER_NAME || 'the user';
const serverHint = () => process.env.RBV_SERVER_HINT || 'user@your-server';

module.exports = { agentName, userName, serverHint };
