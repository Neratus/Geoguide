@password_change
Feature: Scheduled and authenticated password change

  Scenario: A due password requires change after second factor authentication
    Given a verified technical user with email second factor enabled and a due password
    When the user submits the correct password
    Then an email login challenge is issued without access or refresh credentials
    When the user submits the correct login OTP for that challenge
    Then a restricted password change proof is issued without access or refresh credentials
    And the proof cannot access protected business operations
    When the user changes the password using the proof and a valid new password
    Then password change succeeds without issuing a session
    And the proof cannot be reused
    And only the new password can start authentication
    When the user authenticates using the new password and a fresh second factor
    Then authentication succeeds

  Scenario: Password expiry invalidates existing access and refresh permissions
    Given an authenticated technical user with password lifetime enforcement enabled
    When the password becomes due according to the test policy
    Then the saved access token and refresh cookie cannot authorize normal operations
    And reauthentication is required to obtain a password change proof

  Scenario: Password change invalidates every previous session
    Given a technical user authenticated in two independent sessions
    When the user completes an authenticated password change with the current password and any required fresh second factor
    Then password change succeeds without issuing a session
    And both previous access tokens and refresh cookies are rejected
    And only the new password can start authentication

  Scenario: Incorrect current password cannot authorize a voluntary change
    Given an authenticated technical user without a second factor or password expiry
    When the user requests voluntary password change using an incorrect current password
    Then the request is rejected
    And the password is unchanged

  Scenario: Invalid or reused password does not consume a valid change proof
    Given a technical user with a valid restricted password change proof
    When the user attempts to change to a password that violates the password policy
    Then password change is rejected with code "INVALID_INPUT"
    When the user attempts to change to the current password
    Then password change is rejected with code "PASSWORD_REUSE"
    When the user changes the password using the proof and a valid different password
    Then password change succeeds

  Scenario: A password change proof is invalidated by a concurrent credential change
    Given a technical user with a valid restricted password change proof
    When the user completes a separate authorized password recovery
    And attempts to use the previous change proof
    Then password change is rejected with code "INVALID_PASSWORD_CHANGE_PROOF"
    And only the recovered password can start authentication

  Scenario: Password lifetime enforcement can be disabled
    Given a verified technical user with an old password and password lifetime enforcement disabled
    When the user submits the correct password and any required second factor
    Then authentication succeeds without requiring a password change
