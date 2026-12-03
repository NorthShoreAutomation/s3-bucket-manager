package tui

import (
	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/textinput"

	"github.com/dcorbell/s3m/internal/secretfile"
)

type credentialsModel struct {
	accessKeyID string
	secretKey   string
	username    string
	saved       bool
	savePath    string
	saveErr     error // the failed save or copy, shown under the secret
	revealed    bool
	captured    bool
	confirmExit bool
	editingPath bool
	pathInput   textinput.Model
	copyText    func(string) error
	message     string
	returnKeys  bool
	// warned is set when Esc was pressed: the popup does not close on Esc,
	// it says why instead.
	warned bool
	// discard asks before Esc drops a save path the user changed.
	discard discardPrompt
}

// secretGoneWarning is shown when Esc is pressed on the credentials popup,
// and on its leave-without-saving question.
const secretGoneWarning = "You won't see this secret again."

// copiedSecretNote follows a copied secret key or presigned link. The
// clipboard is not cleared afterwards: s3m can't tell whether it still
// holds the secret, and clearing it could discard something the user
// copied since.
const copiedSecretNote = "Copied. Clipboard managers may keep a history."

func newCredentials(username, keyID, secret string) credentialsModel {
	input := textinput.New()
	input.CharLimit = 4096
	path, err := credentialPath(username, keyID)
	input.SetValue(path)
	c := credentialsModel{username: username, accessKeyID: keyID, secretKey: secret, pathInput: input, savePath: path, copyText: clipboard.WriteAll}
	if err != nil {
		c.saveErr = plainError(errorLine(err))
	}
	return c
}

func credentialPath(username, keyID string) (string, error) {
	return secretfile.CredentialPath(username, keyID)
}

// saveCredentialsAt never overwrites a file or follows a symlink; see
// secretfile.SaveCredentials.
func saveCredentialsAt(path, username, keyID, secret string) error {
	return secretfile.SaveCredentials(path, username, keyID, secret)
}

func saveCredentialsToFile(username, keyID, secret string) (string, error) {
	path, err := credentialPath(username, keyID)
	if err != nil {
		return "", err
	}
	if err = saveCredentialsAt(path, username, keyID, secret); err != nil {
		return "", err
	}
	return path, nil
}

// saveLine is the failed save or copy as shown, or "".
func (c credentialsModel) saveLine() string { return shownLine(c.saveErr) }
